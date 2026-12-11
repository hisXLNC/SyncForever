package core

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	httpAddress  = regexp.MustCompile(`^https?://`)
	backupName   = regexp.MustCompile(`^[\w.-]+\.zip$`)
	errNotPinned = errors.New("the certificate is not the one that was trusted")
)

// FetchCertificate downloads the NAS's certificate so it can be trusted explicitly
// (a NAS usually has a self-signed one). It returns the certificate and its fingerprint.
func FetchCertificate(address string) (pemText, fingerprint string, err error) {
	parts, perr := url.Parse(strings.TrimSpace(address))
	if perr != nil || parts.Scheme != "https" || parts.Hostname() == "" {
		return "", "", errf("A certificate only applies to an https:// address.")
	}
	port := parts.Port()
	if port == "" {
		port = "443"
	}
	// Verification is off for this one connection only: its whole purpose is to read a
	// certificate nothing vouches for yet, to show its fingerprint to the player.
	conn, derr := tls.DialWithDialer(&net.Dialer{Timeout: 15 * time.Second}, "tcp",
		net.JoinHostPort(parts.Hostname(), port), &tls.Config{InsecureSkipVerify: true})
	if derr != nil {
		return "", "", errf("Couldn't reach %s to read its certificate (%v).", parts.Hostname(), derr)
	}
	defer conn.Close()
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return "", "", errf("%s didn't present a certificate.", parts.Hostname())
	}
	sum := sha256.Sum256(certs[0].Raw)
	pairs := make([]string, len(sum))
	for i, b := range sum {
		pairs[i] = fmt.Sprintf("%02X", b)
	}
	block := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certs[0].Raw})
	return string(block), strings.Join(pairs, ":"), nil
}

// davClient is just enough WebDAV for a Synology (or Nextcloud, ownCloud, any WebDAV server).
type davClient struct {
	root, base, host string
	auth             string
	client           *http.Client
}

func newDav(conf *WebDAV) (*davClient, error) {
	if conf == nil {
		return nil, errf("The NAS address is missing. Fill it in under Settings.")
	}
	root := strings.TrimRight(strings.TrimSpace(conf.URL), "/")
	if !httpAddress.MatchString(root) {
		return nil, errf("The NAS address must start with https:// (or http://).")
	}
	d := &davClient{root: root, base: root + "/" + CloudSubdir, host: root}
	if parts, err := url.Parse(root); err == nil && parts.Hostname() != "" {
		d.host = parts.Hostname()
	}
	d.auth = "Basic " + base64.StdEncoding.EncodeToString([]byte(conf.User+":"+conf.Password))
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment, ResponseHeaderTimeout: 60 * time.Second,
		DialContext: (&net.Dialer{Timeout: 20 * time.Second}).DialContext, TLSHandshakeTimeout: 20 * time.Second}
	if conf.PinnedCert != "" {
		// Trust exactly the certificate the player accepted, and nothing else.
		block, _ := pem.Decode([]byte(conf.PinnedCert))
		if block == nil {
			return nil, errf("The trusted NAS certificate stored on this PC is unreadable. Trust it again in Settings.")
		}
		pinned := block.Bytes
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true, // replaced by the exact-match check below
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) > 0 && bytes.Equal(raw[0], pinned) {
					return nil
				}
				return errNotPinned
			},
		}
	}
	d.client = &http.Client{Transport: transport}
	return d, nil
}

func (d *davClient) request(method, target string, body io.Reader, size int64, headers map[string]string, sink io.Writer) (int, []byte, error) {
	req, err := http.NewRequest(method, target, body)
	if err != nil {
		return 0, nil, errf("The NAS address isn't valid: %s", d.root)
	}
	if body != nil {
		req.ContentLength = size
	}
	req.Header.Set("Authorization", d.auth)
	req.Header.Set("User-Agent", "SyncForever")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	resp, err := d.client.Do(req)
	if err != nil {
		var unknown x509.UnknownAuthorityError
		var invalid x509.CertificateInvalidError
		var hostname x509.HostnameError
		var verify *tls.CertificateVerificationError
		if errors.Is(err, errNotPinned) || errors.As(err, &unknown) || errors.As(err, &invalid) ||
			errors.As(err, &hostname) || errors.As(err, &verify) {
			return 0, nil, errf("%s uses a certificate this PC doesn't trust (common on a NAS). "+
				"Use 'Trust this NAS's certificate' in Settings, or setup --webdav-trust.", d.host)
		}
		reason := err
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			reason = urlErr.Err
		}
		return 0, nil, errf("Can't reach %s (%v). Is this PC on the same network or VPN as the NAS?", d.host, reason)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 401:
		return 0, nil, errf("%s rejected the user name or password.", d.host)
	case 403:
		return 0, nil, errf("%s says this user isn't allowed to use that folder.", d.host)
	}
	if resp.StatusCode >= 300 && resp.StatusCode != 207 {
		io.Copy(io.Discard, resp.Body)
		return resp.StatusCode, nil, nil
	}
	if sink != nil {
		if _, err := io.Copy(sink, resp.Body); err != nil {
			return 0, nil, errf("The connection to %s broke off (%v). Try again.", d.host, err)
		}
		return resp.StatusCode, nil, nil
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, nil, errf("The connection to %s broke off (%v). Try again.", d.host, err)
	}
	return resp.StatusCode, data, nil
}

func (d *davClient) ensureDirs() error {
	for _, target := range []string{d.base, d.base + "/snapshots"} {
		status, _, err := d.request("MKCOL", target, nil, 0, nil, nil)
		if err != nil {
			return err
		}
		if status == 404 || status == 409 {
			return errf("The folder in the NAS address doesn't exist: %s", d.root)
		}
		if status >= 500 {
			return errf("%s answered with an error (%d).", d.host, status)
		}
	}
	return nil
}

func (d *davClient) list() (map[string]bool, error) {
	status, body, err := d.request("PROPFIND", d.base+"/snapshots/", nil, 0, map[string]string{"Depth": "1"}, nil)
	if err != nil {
		return nil, err
	}
	if status != 207 {
		return nil, errf("Couldn't list the backups on %s (answer %d). Check the address.", d.host, status)
	}
	names := map[string]bool{}
	decoder := xml.NewDecoder(bytes.NewReader(body))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errf("Couldn't understand the list of backups from %s. Check the address.", d.host)
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "href" || start.Name.Space != "DAV:" {
			continue
		}
		var href string
		if decoder.DecodeElement(&href, &start) != nil {
			continue
		}
		href = strings.TrimRight(strings.TrimSpace(href), "/")
		name := href[strings.LastIndex(href, "/")+1:]
		if decoded, err := url.PathUnescape(name); err == nil {
			name = decoded
		}
		if backupName.MatchString(name) {
			names[name] = true
		}
	}
	return names, nil
}

// download fetches one file; it reports false if the NAS doesn't have it.
func (d *davClient) download(remote, dest string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return false, err
	}
	partial := dest + ".partial"
	out, err := os.Create(partial)
	if err != nil {
		return false, err
	}
	status, _, err := d.request("GET", d.base+"/"+remote, nil, 0, nil, out)
	if cerr := out.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil || status != 200 {
		os.Remove(partial)
		return false, err
	}
	return true, os.Rename(partial, dest)
}

func (d *davClient) put(local, target string) (int, error) {
	f, err := os.Open(local)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	status, _, err := d.request("PUT", target, f, info.Size(), nil, nil)
	return status, err
}

func stored(status int) bool { return status == 200 || status == 201 || status == 204 }

func (d *davClient) upload(local, remote string) error {
	target := d.base + "/" + remote
	// Upload under a temporary name so other PCs never see half a file.
	status, err := d.put(local, target+".partial")
	if err != nil {
		return err
	}
	if stored(status) {
		status, _, err = d.request("MOVE", target+".partial", nil, 0,
			map[string]string{"Destination": target, "Overwrite": "T"}, nil)
		if err != nil {
			return err
		}
		if stored(status) {
			return nil
		}
		d.request("DELETE", target+".partial", nil, 0, nil, nil)
	}
	status, err = d.put(local, target)
	if err != nil {
		return err
	}
	if !stored(status) {
		return errf("Uploading %s to %s failed (answer %d).", remote, d.host, status)
	}
	return nil
}

func (d *davClient) remove(remote string) {
	d.request("DELETE", d.base+"/"+remote, nil, 0, nil, nil)
}

type remoteState struct {
	dav     *davClient
	names   map[string]bool
	options []byte
}

func sortedNames(names map[string]bool) []string {
	list := make([]string, 0, len(names))
	for name := range names {
		list = append(list, name)
	}
	sort.Strings(list)
	return list
}

// remotePull mirrors the NAS into a local working folder (newest backup only unless needAll).
func (s *Session) remotePull(needAll bool) error {
	dav, err := newDav(s.Cfg.WebDAV)
	if err != nil {
		return err
	}
	if err := dav.ensureDirs(); err != nil {
		return err
	}
	names, err := dav.list()
	if err != nil {
		return err
	}
	folder := s.SnapshotDir()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	for _, cached := range zipsIn(folder) {
		if !names[filepath.Base(cached)] {
			os.Remove(cached)
		}
	}
	found, err := dav.download("options.json", s.optionsFile())
	if err != nil {
		return err
	}
	if !found {
		os.Remove(s.optionsFile())
	}
	data, _ := os.ReadFile(s.optionsFile())
	opt, _ := loadOptions(s.optionsFile())
	wanted := sortedNames(names)
	if !needAll && len(wanted) > 1 {
		// The newest backup, and the main PC's newest if there is a main PC.
		newest, main := wanted[len(wanted)-1], newestFrom(wanted, opt.Main)
		wanted = []string{newest}
		if main != "" && main != newest {
			wanted = []string{main, newest}
		}
	}
	for _, name := range wanted {
		if !isFile(filepath.Join(folder, name)) {
			s.say("Downloading %s from %s...", name, dav.host)
			if _, err := dav.download("snapshots/"+name, filepath.Join(folder, name)); err != nil {
				return err
			}
		}
	}
	s.remote = &remoteState{dav: dav, names: names, options: data}
	return nil
}

func (s *Session) remotePush() error {
	if s.remote == nil {
		return nil
	}
	dav, names := s.remote.dav, s.remote.names
	folder := s.SnapshotDir()
	for _, snap := range zipsIn(folder) {
		name := filepath.Base(snap)
		if !names[name] {
			s.say("Uploading %s to %s...", name, dav.host)
			if err := dav.upload(snap, "snapshots/"+name); err != nil {
				return err
			}
			names[name] = true
		}
	}
	for _, old := range replaced(sortedNames(names), s.Opt.Every) {
		dav.remove("snapshots/" + old)
		delete(names, old)
		os.Remove(filepath.Join(folder, old))
	}
	all := sortedNames(names)
	if len(all) > s.Opt.Keep {
		mainNewest := newestFrom(all, s.Opt.Main) // never removed: the other PCs need it
		for _, old := range all[:len(all)-s.Opt.Keep] {
			if old == mainNewest {
				continue
			}
			dav.remove("snapshots/" + old)
			delete(names, old)
			os.Remove(filepath.Join(folder, old))
		}
	}
	data, _ := os.ReadFile(s.optionsFile())
	if len(data) > 0 && !bytes.Equal(data, s.remote.options) {
		if err := dav.upload(s.optionsFile(), "options.json"); err != nil {
			return err
		}
		s.remote.options = data
	}
	return nil
}
