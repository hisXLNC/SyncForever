package core

import (
	"os"
	"path/filepath"
	"strings"
)

// ---------------------------------------------------------------- a second place for backups

// Place is a second place this PC also copies its backups to, apart from the place all the PCs
// sync through: a folder (such as another cloud drive) or a NAS. It's this PC's own choice.
type Place struct {
	Storage string  `json:"storage"` // "folder" or "webdav"
	Dir     string  `json:"dir,omitempty"`
	WebDAV  *WebDAV `json:"webdav,omitempty"`
	Keep    int     `json:"keep"` // how many of this PC's backups are kept there
}

// Label says where the second place is, in words a player recognises.
func (p *Place) Label() string {
	if p.Storage == "webdav" && p.WebDAV != nil {
		return strings.TrimRight(p.WebDAV.URL, "/") + "/" + CloudSubdir
	}
	return filepath.Join(p.Dir, CloudSubdir)
}

// ExtraLabel says where this PC also copies its backups, or "" if nowhere.
func (s *Session) ExtraLabel() string {
	if s.Cfg.Extra == nil {
		return ""
	}
	return s.Cfg.Extra.Label()
}

// ownOldest lists the backups of this PC among names (oldest first) beyond the newest keep.
// Other PCs' backups are never touched: the second place may be another PC's main place.
func (s *Session) ownOldest(names []string, keep int) []string {
	var own []string
	for _, name := range names {
		if samePC(pcOfName(name), s.Cfg.PCName) {
			own = append(own, name)
		}
	}
	gone := replaced(own, s.Opt.Every) // a newer backup of the same hour, day or week replaced these
	dropped := map[string]bool{}
	for _, name := range gone {
		dropped[name] = true
	}
	var left []string
	for _, name := range own {
		if !dropped[name] {
			left = append(left, name)
		}
	}
	if len(left) > keep {
		gone = append(gone, left[:len(left)-keep]...)
	}
	return gone
}

// copyToExtra copies a backup just made to the second place. A copy that can't be made never
// undoes the backup; it is only reported.
func (s *Session) copyToExtra(backup string) {
	p := s.Cfg.Extra
	if p == nil {
		return
	}
	keep := p.Keep
	if keep < 1 {
		keep = DefaultKeep
	}
	var err error
	if p.Storage == "webdav" {
		err = s.uploadToExtra(p, backup, keep)
	} else {
		err = s.copyToExtraFolder(p, backup, keep)
	}
	if err != nil {
		s.say("Couldn't also back up to %s (%v). The backup in %s is fine; the next backup tries again.",
			p.Label(), err, s.StorageLabel())
		return
	}
	s.say("Also backed up to %s", p.Label())
}

func (s *Session) copyToExtraFolder(p *Place, backup string, keep int) error {
	if !isDir(p.Dir) {
		return errf("the folder isn't there")
	}
	folder := filepath.Join(p.Dir, CloudSubdir, "snapshots")
	// Earlier backups that didn't arrive (the drive was away) go too, so nothing is missed.
	for _, name := range s.notYetIn(zipsIn(folder), backup) {
		if err := copyFile(name, filepath.Join(folder, filepath.Base(name))); err != nil {
			return err
		}
	}
	options := filepath.Join(p.Dir, CloudSubdir, "options.json")
	if !isFile(options) { // so the place can be chosen as the main place one day, as it is
		saveOptions(options, s.Opt)
	}
	for _, old := range s.ownOldest(zipsIn(folder), keep) {
		os.Remove(old)
	}
	return nil
}

func (s *Session) uploadToExtra(p *Place, backup string, keep int) error {
	dav, err := newDav(p.WebDAV)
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
	there := sortedNames(names)
	for _, name := range s.notYetIn(there, backup) {
		if err := dav.upload(name, "snapshots/"+filepath.Base(name)); err != nil {
			return err
		}
		names[filepath.Base(name)] = true
	}
	tmp := filepath.Join(s.Home, "extra-options.json")
	defer os.Remove(tmp)
	if found, err := dav.download("options.json", tmp); err == nil && !found {
		if saveOptions(tmp, s.Opt) == nil {
			dav.upload(tmp, "options.json")
		}
	}
	for _, old := range s.ownOldest(sortedNames(names), keep) {
		dav.remove("snapshots/" + old)
	}
	return nil
}

// notYetIn lists the backup just made, and this PC's own backups still in the main place that
// the second place hasn't got, oldest first.
func (s *Session) notYetIn(there []string, backup string) []string {
	have := map[string]bool{}
	for _, name := range there {
		have[filepath.Base(name)] = true
	}
	var out []string
	for _, snap := range s.ListSnapshots() {
		if snap != backup && !have[filepath.Base(snap)] && samePC(pcOfName(snap), s.Cfg.PCName) {
			out = append(out, snap)
		}
	}
	if !have[filepath.Base(backup)] {
		out = append(out, backup)
	}
	return out
}

// checkExtra tidies the second place chosen in Settings and proves it can be used.
func (a *App) checkExtra(in *Place, main *Session) (*Place, error) {
	if in == nil || in.Storage == "" || in.Storage == "none" {
		return nil, nil
	}
	p := *in
	if p.Keep < 1 || p.Keep > 999 {
		p.Keep = DefaultKeep
	}
	if p.Storage == "webdav" {
		if p.WebDAV == nil || strings.TrimSpace(p.WebDAV.URL) == "" {
			return nil, errf("The address of the NAS to also back up to is missing.")
		}
		dav := *p.WebDAV
		dav.URL = strings.TrimRight(strings.TrimSpace(dav.URL), "/")
		p.WebDAV, p.Dir = &dav, ""
		if main.usesWebDAV() && main.Cfg.WebDAV != nil && strings.EqualFold(main.Cfg.WebDAV.URL, dav.URL) {
			return nil, errf("The NAS to also back up to is the place your backups are kept already. Choose another place.")
		}
		client, err := newDav(&dav)
		if err != nil {
			return nil, err
		}
		if err := client.ensureDirs(); err != nil { // proves the address, user name and password work
			return nil, err
		}
		if _, err := client.list(); err != nil {
			return nil, err
		}
		return &p, nil
	}
	p.Storage, p.WebDAV = "folder", nil
	if strings.TrimSpace(p.Dir) == "" || !isDir(absolute(p.Dir)) {
		return nil, errf("The folder to also back up to doesn't exist: %s", p.Dir)
	}
	p.Dir = absolute(p.Dir)
	if !main.usesWebDAV() && a.samePath(p.Dir, main.Cfg.CloudDir) {
		return nil, errf("The folder to also back up to is the place your backups are kept already. Choose another place.")
	}
	if err := os.MkdirAll(filepath.Join(p.Dir, CloudSubdir, "snapshots"), 0o755); err != nil {
		return nil, errf("Couldn't create a folder for the backups in %s (%v).", p.Dir, err)
	}
	return &p, nil
}
