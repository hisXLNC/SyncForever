// Package update finds a newer SyncForever on GitHub and swaps it in for the running program.
package update

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// API is where releases are listed. Tests point it at a stand-in server.
var API = "https://api.github.com/repos/hisXLNC/SyncForever/releases?per_page=10"

var client = &http.Client{Timeout: 5 * time.Minute}

// Release is a version that can be installed.
type Release struct {
	Version string // e.g. v0.9.3
	Page    string // its page on GitHub
	asset   string // download address of the program for this PC
	sums    string // download address of SHA256SUMS.txt
	name    string // the program's file name in the release
}

type ghRelease struct {
	Tag     string `json:"tag_name"`
	Draft   bool   `json:"draft"`
	HTMLURL string `json:"html_url"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// parse turns "v0.9.12" into numbers; ok is false for anything else (such as "dev").
func parse(version string) (parts [3]int, ok bool) {
	fields := strings.Split(strings.TrimPrefix(strings.TrimSpace(version), "v"), ".")
	if len(fields) != 3 {
		return parts, false
	}
	for i, field := range fields {
		n, err := strconv.Atoi(field)
		if err != nil || n < 0 {
			return parts, false
		}
		parts[i] = n
	}
	return parts, true
}

// Newer reports whether version a is newer than b.
func Newer(a, b string) bool {
	x, okA := parse(a)
	y, okB := parse(b)
	if !okA || !okB {
		return false
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i]
		}
	}
	return false
}

// AssetName is the file in a release that is this program, on this kind of PC.
func AssetName(exe string) string {
	switch runtime.GOOS {
	case "windows":
		if strings.HasPrefix(strings.ToLower(filepath.Base(exe)), "syncforever-cli") {
			return "syncforever-cli.exe"
		}
		return "SyncForever.exe"
	case "darwin":
		if runtime.GOARCH == "arm64" {
			return "syncforever-mac-apple-silicon"
		}
		return "syncforever-mac-intel"
	}
	return "syncforever-linux"
}

func get(url string) (*http.Response, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "SyncForever-updater")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub answered %s", resp.Status)
	}
	return resp, nil
}

// Numbered reports whether a version is a numbered release, as opposed to a test build.
func Numbered(version string) bool {
	_, ok := parse(version)
	return ok
}

// Check returns the newest release that is newer than current and has a download for this PC,
// or nil when this is the newest. Versions that aren't numbered (test builds) never update.
func Check(current, exe string) (*Release, error) {
	best, _, err := CheckAll(current, exe)
	return best, err
}

// CheckAll is Check that also names a newer release whose download isn't ready yet (GitHub
// is still building it), if that is newer than the one returned.
func CheckAll(current, exe string) (best *Release, pending string, err error) {
	if _, ok := parse(current); !ok {
		return nil, "", nil
	}
	resp, err := get(API)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	var list []ghRelease
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
		return nil, "", err
	}
	want := AssetName(exe)
	for _, r := range list {
		if r.Draft || !Newer(r.Tag, current) || (best != nil && !Newer(r.Tag, best.Version)) {
			continue
		}
		found := &Release{Version: r.Tag, Page: r.HTMLURL, name: want}
		for _, a := range r.Assets {
			switch a.Name {
			case want:
				found.asset = a.URL
			case "SHA256SUMS.txt":
				found.sums = a.URL
			}
		}
		if found.asset != "" && found.sums != "" {
			best = found
		} else if !r.Draft && Newer(r.Tag, current) && (pending == "" || Newer(r.Tag, pending)) {
			pending = r.Tag // still building, or nothing for this PC
		}
	}
	if best != nil && pending != "" && !Newer(pending, best.Version) {
		pending = ""
	}
	return best, pending, nil
}

func expectedSum(r *Release) (string, error) {
	resp, err := get(r.sums)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(io.LimitReader(resp.Body, 1<<20))
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) == 2 && strings.TrimPrefix(fields[1], "*") == r.name {
			return strings.ToLower(fields[0]), nil
		}
	}
	return "", errors.New("the download's checksum isn't listed")
}

// Install downloads the release, checks it against the release's checksums, and puts it in
// place of the program at exe. The running program keeps working; the new one is used from
// its next start. The old copy is left next to it as exe+".old" until Cleanup.
func Install(r *Release, exe string) error {
	sum, err := expectedSum(r)
	if err != nil {
		return fmt.Errorf("couldn't check the download (%v)", err)
	}
	resp, err := get(r.asset)
	if err != nil {
		return fmt.Errorf("couldn't download the update (%v)", err)
	}
	defer resp.Body.Close()
	fresh := exe + ".new"
	out, err := os.OpenFile(fresh, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return fmt.Errorf("couldn't save the update next to SyncForever (%v)", err)
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), io.LimitReader(resp.Body, 200<<20))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		os.Remove(fresh)
		return fmt.Errorf("the download stopped part way (%v)", err)
	}
	if hex.EncodeToString(h.Sum(nil)) != sum {
		os.Remove(fresh)
		return errors.New("the download doesn't match its checksum, so it wasn't used")
	}
	old := exe + ".old"
	os.Remove(old)
	// A running program can't be overwritten on Windows, but it can be renamed.
	if err := os.Rename(exe, old); err != nil {
		os.Remove(fresh)
		return fmt.Errorf("couldn't replace SyncForever (%v)", err)
	}
	if err := os.Rename(fresh, exe); err != nil {
		os.Rename(old, exe)
		os.Remove(fresh)
		return fmt.Errorf("couldn't replace SyncForever (%v)", err)
	}
	return nil
}

// Cleanup removes the copy left behind by the last update, once nothing is using it.
func Cleanup(exe string) {
	old := exe + ".old"
	for i := 0; i < 20; i++ {
		if err := os.Remove(old); err == nil || os.IsNotExist(err) {
			return
		}
		time.Sleep(time.Second) // the previous version may still be closing
	}
}
