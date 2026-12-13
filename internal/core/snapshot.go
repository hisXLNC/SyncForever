package core

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Session is one run against this PC's setup and the shared options.
type Session struct {
	*App
	Cfg        Config
	Opt        Options
	Only       []string // a restore puts back only these parts (by 'set' name); empty means all
	OnlyAddons []string // a restore puts back only these addons' settings and files; empty means all
	DryRun     bool     // a restore only says what it would change
	remote     *remoteState
	askIfNewer bool // a restore the player started asks before replacing files changed after the backup
	sharing    bool // the backup being made shares a restore with the other PCs
	// Auto is set when the sync wasn't asked for by the player (the game closed): then it backs
	// up only when one is due (see pace.go).
	Auto bool
}

type root struct{ Name, Dir string }

func (s *Session) WtfDir() string {
	if s.Cfg.WtfDir != "" {
		return s.Cfg.WtfDir
	}
	return filepath.Join(s.Cfg.WowDir, "WTF")
}

func (s *Session) AddonsDir() string {
	if s.Cfg.AddonsDir != "" {
		return s.Cfg.AddonsDir
	}
	return filepath.Join(s.Cfg.WowDir, "Interface", "AddOns")
}

// ---------------------------------------------------------------- only my account
//
// On a PC several people play on, each person can sync only their own WoW account's settings
// (WTF/Account/<name>). Everything the people on the PC share is then left alone: graphics and
// sound (Config.wtf), the installed addons, and every other account's folder.

// OnlyMine says whether this PC syncs only one WoW account.
func (s *Session) OnlyMine() bool { return s.Cfg.Account != "" }

// eff is the options as they apply on this PC: with only one account synced, the parts shared
// by everyone on the PC are off whatever the other PCs use.
func (s *Session) eff(opt Options) Options {
	if s.OnlyMine() {
		opt.Graphics, opt.Sound, opt.AddonFiles = false, false, false
	}
	return opt
}

// SharedPart says whether a part is shared by everyone on a PC, so it isn't synced when only
// one account is.
func SharedPart(name string) bool {
	return name == "graphics" || name == "sound" || name == "addon-files"
}

func accountPrefix(account string) string { return "wtf/account/" + strings.ToLower(account) + "/" }

// inAccount says whether a file (by its name in a backup) is in an account's folder.
func inAccount(arc, account string) bool {
	return strings.HasPrefix(strings.ToLower(arc), accountPrefix(account))
}

// inScope says whether a file is one this PC syncs.
func (s *Session) inScope(arc string) bool { return !s.OnlyMine() || inAccount(arc, s.Cfg.Account) }

// AccountsIn lists the WoW accounts that have settings in a WTF folder, the one played most
// recently first.
func AccountsIn(wtf string) []string {
	entries, err := os.ReadDir(filepath.Join(wtf, "Account"))
	if err != nil {
		return nil
	}
	type acc struct {
		name string
		when time.Time
	}
	var list []acc
	for _, e := range entries {
		if !e.IsDir() || strings.EqualFold(e.Name(), "SavedVariables") {
			continue
		}
		when := time.Time{}
		filepath.WalkDir(filepath.Join(wtf, "Account", e.Name()), func(_ string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				if info, err := d.Info(); err == nil && info.ModTime().After(when) {
					when = info.ModTime()
				}
			}
			return nil
		})
		list = append(list, acc{e.Name(), when})
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].when.Equal(list[j].when) {
			return list[i].when.After(list[j].when)
		}
		return list[i].name < list[j].name
	})
	out := make([]string, len(list))
	for i, a := range list {
		out[i] = a.name
	}
	return out
}

// ---------------------------------------------------------------- the main PC

// samePC reports whether two PC names are the same PC, as backup file names spell them.
func samePC(a, b string) bool {
	return a != "" && b != "" && strings.EqualFold(SafeName(a), SafeName(b))
}

// IsMain reports whether this PC is the main PC, the one all the others take their settings from.
func (s *Session) IsMain() bool { return samePC(s.Opt.Main, s.Cfg.PCName) }

// Follows reports whether this PC takes its settings from another PC, the main PC. Its own
// changes stay on it and are never uploaded.
func (s *Session) Follows() bool { return s.Opt.Main != "" && !s.IsMain() }

// pcOfName gives the PC part of a backup's file name: "20250101-120000_Desktop.zip" -> "Desktop".
func pcOfName(name string) string {
	name = strings.TrimSuffix(filepath.Base(name), ".zip")
	if i := strings.Index(name, "_"); i >= 0 {
		return name[i+1:]
	}
	return ""
}

// newestFrom picks the newest backup that counts: with a main PC, only the main PC's own.
// names must be sorted oldest first.
func newestFrom(names []string, main string) string {
	for i := len(names) - 1; i >= 0; i-- {
		if main == "" || samePC(pcOfName(names[i]), main) {
			return names[i]
		}
	}
	return ""
}

// KnownPCs lists this PC and every PC with a backup, newest backup first after this PC.
func (s *Session) KnownPCs() []string {
	out := []string{}
	add := func(name string) {
		for _, have := range out {
			if samePC(have, name) {
				return
			}
		}
		if name != "" {
			out = append(out, name)
		}
	}
	add(s.Cfg.PCName)
	names := s.ListSnapshots()
	if s.remote != nil {
		names = sortedNames(s.remote.names)
	}
	for i := len(names) - 1; i >= 0; i-- {
		add(pcOfName(names[i])) // PC names are kept file-name safe, so this is the name itself
	}
	add(s.Opt.Main)
	return out
}

func (s *Session) roots(opt Options) []root {
	opt = s.eff(opt)
	list := []root{{"WTF", s.WtfDir()}}
	if opt.AddonFiles {
		list = append(list, root{"AddOns", s.AddonsDir()})
	}
	return list
}

func (s *Session) rootDir(name string) string {
	if name == "AddOns" {
		return s.AddonsDir()
	}
	return s.WtfDir()
}

func (s *Session) cloudRoot() string        { return filepath.Join(s.Cfg.CloudDir, CloudSubdir) }
func (s *Session) SnapshotDir() string      { return filepath.Join(s.cloudRoot(), "snapshots") }
func (s *Session) optionsFile() string      { return filepath.Join(s.cloudRoot(), "options.json") }
func (s *Session) usesWebDAV() bool         { return s.Cfg.Storage == "webdav" }
func (s *Session) saveSharedOptions() error { return saveOptions(s.optionsFile(), s.Opt) }

// StorageLabel says where the backups are kept, for showing to the player.
func (s *Session) StorageLabel() string {
	if s.usesWebDAV() && s.Cfg.WebDAV != nil {
		return strings.TrimRight(s.Cfg.WebDAV.URL, "/") + "/" + CloudSubdir
	}
	return s.cloudRoot()
}

// Category says which switch a file belongs to.
func Category(arc string) string {
	lower := strings.ToLower(arc)
	if strings.HasPrefix(lower, "addons/") {
		return "include_addons"
	}
	if lower == "wtf/config.wtf" {
		return "include_graphics" // never copied as a file; see config.go
	}
	name := lower[strings.LastIndex(lower, "/")+1:]
	if strings.Contains(lower, "/savedvariables/") && !strings.HasPrefix(name, "blizzard_") {
		return "include_addon_settings"
	}
	if name == "addons.txt" {
		return "include_addon_list" // which addons are on for each character
	}
	if IsGameCache(name) {
		return "include_game_caches"
	}
	return "include_game_settings"
}

// IsGameCache says whether a file in WTF is one of the game's caches of what it also keeps on
// its server, checked against cache.md5. Putting back an old copy clashes with the server's
// copy, so these are only restored when chosen.
func IsGameCache(name string) bool {
	name = strings.ToLower(name[strings.LastIndex(name, "/")+1:])
	switch name {
	case "config-cache.wtf", "bindings-cache.wtf", "macros-cache.txt", "chat-cache.txt", "layout-local.txt", "cache.md5":
		return true
	}
	return strings.HasPrefix(name, "edit-mode-cache-") || strings.HasPrefix(name, "flagged-cache-")
}

// IsKeybindFile says whether a file holds keybindings: the account's or a character's key
// bindings, or click bindings.
func IsKeybindFile(arc string) bool {
	name := strings.ToLower(arc[strings.LastIndex(arc, "/")+1:])
	return name == "bindings-cache.wtf" || name == "click-bindings-cache.txt"
}

// emptyKeybinds says whether a file is an empty keybindings file. The game writes one now and
// then; backing it up would let a restore wipe real keybindings, so it is left out.
func emptyKeybinds(arc string, d os.DirEntry) bool {
	if !IsKeybindFile(arc) {
		return false
	}
	info, err := d.Info()
	return err == nil && info.Size() == 0
}

func skipped(arc string, opt Options) bool {
	lower := strings.ToLower(arc)
	for _, suffix := range []string{".bak", ".old", ".tmp"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	if lower == "wtf/config.wtf" || !opt.Map()[Category(arc)] || leftOutAddon(arc, opt.Addons) {
		return true
	}
	return strings.HasSuffix(lower, "/savedvariables/"+strings.ToLower(AddonName)+".lua") // our own status note
}

// collect maps archive name -> local path for every file that takes part in the sync.
func (s *Session) collect(opt Options) (map[string]string, error) {
	files := map[string]string{}
	for _, r := range s.roots(opt) {
		if !isDir(r.Dir) {
			continue
		}
		err := filepath.WalkDir(r.Dir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			rel, err := filepath.Rel(r.Dir, path)
			if err != nil {
				return err
			}
			arc := r.Name + "/" + filepath.ToSlash(rel)
			if !skipped(arc, opt) && s.inScope(arc) && !emptyKeybinds(arc, d) {
				files[arc] = path
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func stateHash(files, config map[string]string) (string, error) {
	h := sha256.New()
	for _, arc := range sortedKeys(files) {
		fh, err := fileHash(files[arc])
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%s\n", arc, fh)
	}
	// Only present when graphics or sound is on, so other backups keep the same fingerprint.
	lowered := map[string]string{}
	for name, value := range config {
		lowered[strings.ToLower(name)] = value
	}
	for _, name := range sortedKeys(lowered) {
		fmt.Fprintf(h, "%s\x00%s=%s\n", ConfigArc, name, lowered[name])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// picture is what takes part in the sync on this PC right now.
type picture struct {
	files  map[string]string // archive name -> local path
	config map[string]string // Config.wtf settings of the kinds switched on
	digest string            // fingerprint of both; empty when there is nothing
}

func (p *picture) empty() bool { return len(p.files) == 0 && len(p.config) == 0 }

func (s *Session) look(opt Options) (*picture, error) {
	files, err := s.collect(opt)
	if err != nil {
		return nil, err
	}
	config, err := s.configValues(opt)
	if err != nil {
		return nil, err
	}
	p := &picture{files: files, config: config}
	if !p.empty() {
		if p.digest, err = stateHash(files, config); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func fileCRC(path string) (uint32, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	h := crc32.NewIEEE()
	if _, err := io.Copy(h, f); err != nil {
		return 0, err
	}
	return h.Sum32(), nil
}

func isReadOnly(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().Perm()&0o200 == 0
}

// ---------------------------------------------------------------- backups on disk

// Manifest is the record inside every backup.
type Manifest struct {
	PC        string          `json:"pc"`
	Time      int64           `json:"time"`
	Hash      string          `json:"hash"`
	MadeUTC   string          `json:"made_utc"`
	MadeLocal string          `json:"made_local"`
	Game      string          `json:"game"`
	Files     int             `json:"files"`
	Bytes     int64           `json:"bytes"`
	Roots     []string        `json:"roots"`
	Opts      map[string]bool `json:"opts"`
	// Graphics and sound settings from Config.wtf (older versions stored the whole file instead).
	Config map[string]string `json:"config,omitempty"`
	// Account is set when the backup holds only that WoW account's settings.
	Account string `json:"account,omitempty"`
	// Addons are the only addons the backup was made with; none means every addon.
	Addons []string `json:"addons,omitempty"`
}

func zipsIn(folder string) []string {
	matches, _ := filepath.Glob(filepath.Join(folder, "*.zip"))
	sort.Strings(matches)
	return matches
}

// ListSnapshots returns the backups in the cloud folder, oldest first.
func (s *Session) ListSnapshots() []string { return zipsIn(s.SnapshotDir()) }

// LocalBackupList returns the safety copies made before restores, oldest first.
func (s *Session) LocalBackupList() []string { return zipsIn(s.LocalBackups()) }

// LocalCopyList lists this PC's own copies of its backups, oldest first.
func (s *Session) LocalCopyList() []string { return zipsIn(s.LocalCopies()) }

// keepLocalCopy puts a copy of a backup just made on this PC, then removes the oldest copies
// beyond the number kept. A copy that can't be made never undoes the backup.
func (s *Session) keepLocalCopy(backup string) {
	if s.Cfg.LocalKeep < 1 {
		return
	}
	folder := s.LocalCopies()
	dest := filepath.Join(folder, filepath.Base(backup))
	if err := copyFile(backup, dest); err != nil {
		s.say("Couldn't keep a copy of this backup on this PC (%v). The backup itself is fine.", err)
		return
	}
	thinOut(folder, s.Opt.Every)
	prune(folder, s.Cfg.LocalKeep, dest)
}

// copyFile copies a file through a temporary name, so a half-written copy is never left behind.
func copyFile(from, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	src, err := os.Open(from)
	if err != nil {
		return err
	}
	defer src.Close()
	partial := strings.TrimSuffix(to, ".zip") + ".partial"
	out, err := os.Create(partial)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		os.Remove(partial)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(partial)
		return err
	}
	if err := os.Rename(partial, to); err != nil {
		os.Remove(partial)
		return err
	}
	return nil
}

// ReadManifest reads the record inside a backup.
func ReadManifest(path string) (*Manifest, error) {
	notYet := errf("The backup %s can't be read yet. Your cloud drive app may still be downloading it - "+
		"wait for it to finish syncing and try again.", filepath.Base(path))
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, notYet
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != ManifestName {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, notYet
		}
		defer rc.Close()
		var m Manifest
		if json.NewDecoder(rc).Decode(&m) != nil {
			return nil, notYet
		}
		if m.PC == "" {
			m.PC = "?"
		}
		return &m, nil
	}
	return nil, notYet
}

func (s *Session) writeSnapshot(p *picture, folder string, opt Options) (string, error) {
	files := p.files
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	// Names sort by time. Always sort after the newest existing backup, even if
	// two PCs back up in the same second or their clocks disagree slightly.
	when := time.Now().UTC().Truncate(time.Second)
	if existing := zipsIn(folder); len(existing) > 0 {
		name := filepath.Base(existing[len(existing)-1])
		if len(name) >= 15 {
			if newest, err := time.Parse("20060102-150405", name[:15]); err == nil && !newest.Before(when) {
				when = newest.Add(time.Second)
			}
		}
	}
	target := filepath.Join(folder, when.Format("20060102-150405")+"_"+SafeName(s.Cfg.PCName)+".zip")
	partial := strings.TrimSuffix(target, ".zip") + ".partial"
	out, err := os.Create(partial)
	if err != nil {
		return "", err
	}
	fail := func(err error) (string, error) {
		out.Close()
		os.Remove(partial)
		return "", err
	}
	zw := zip.NewWriter(out)
	var total int64
	for _, arc := range sortedKeys(files) {
		info, err := os.Stat(files[arc])
		if err != nil {
			return fail(err)
		}
		header := &zip.FileHeader{Name: arc, Method: zip.Deflate, Modified: info.ModTime()}
		w, err := zw.CreateHeader(header)
		if err != nil {
			return fail(err)
		}
		src, err := os.Open(files[arc])
		if err != nil {
			return fail(err)
		}
		n, err := io.Copy(w, src)
		src.Close()
		if err != nil {
			return fail(err)
		}
		total += n
	}
	var rootNames []string
	for _, r := range s.roots(opt) {
		rootNames = append(rootNames, r.Name)
	}
	sort.Strings(rootNames)
	now := time.Now()
	manifest, _ := json.Marshal(Manifest{PC: s.Cfg.PCName, Time: now.Unix(), Hash: p.digest,
		MadeUTC: now.UTC().Format("2006-01-02 15:04:05 UTC"), MadeLocal: now.Format("2006-01-02 15:04:05 -0700"),
		Game: filepath.Base(s.Cfg.WowDir), Files: len(files), Bytes: total, Roots: rootNames, Opts: s.eff(opt).Map(),
		Config: p.config, Account: s.Cfg.Account, Addons: opt.Addons})
	w, err := zw.Create(ManifestName)
	if err != nil {
		return fail(err)
	}
	if _, err := w.Write(manifest); err != nil {
		return fail(err)
	}
	if err := zw.Close(); err != nil {
		return fail(err)
	}
	if err := out.Close(); err != nil {
		os.Remove(partial)
		return "", err
	}
	if err := os.Rename(partial, target); err != nil {
		os.Remove(partial)
		return "", err
	}
	return target, nil
}

func prune(folder string, keep int, except string) {
	snaps := zipsIn(folder)
	if keep < 1 || len(snaps) <= keep {
		return
	}
	for _, old := range snaps[:len(snaps)-keep] {
		if old != except {
			os.Remove(old)
		}
	}
}

func (s *Session) saveState(digest, snapshotName string) error {
	old := s.loadState()
	return writeJSON(s.stateFile(), state{LastHash: digest, LastSnapshot: snapshotName, Opts: s.Opt.Map(), Addons: s.Opt.Addons,
		RestoredAt: old.RestoredAt, RestoredFrom: old.RestoredFrom, RestoredBackup: old.RestoredBackup})
}

func (s *Session) loadState() state {
	var st state
	readJSON(s.stateFile(), &st)
	return st
}

func (s *Session) snapshotCount() int {
	if s.remote != nil {
		return len(s.remote.names)
	}
	return len(s.ListSnapshots())
}

// writeStatus leaves a note the in-game addon reads at login (its SavedVariables file).
func (s *Session) writeStatus(action, sourcePC string) {
	accountRoot := filepath.Join(s.WtfDir(), "Account")
	entries, err := os.ReadDir(accountRoot)
	if err != nil {
		return
	}
	restore := ""
	if st := s.loadState(); st.RestoredAt != 0 {
		// The last restore stays in the note after later backups, so the game can still show it.
		restore = fmt.Sprintf("\t[\"lastRestore\"] = %d,\n\t[\"lastRestoreFrom\"] = \"%s\",\n\t[\"lastRestoreBackup\"] = %d,\n",
			st.RestoredAt, SafeName(st.RestoredFrom), st.RestoredBackup)
	}
	body := fmt.Sprintf("SyncForeverDB = {\n\t[\"lastSync\"] = %d,\n\t[\"lastAction\"] = \"%s\",\n"+
		"\t[\"lastPC\"] = \"%s\",\n\t[\"thisPC\"] = \"%s\",\n\t[\"snapshots\"] = %d,\n%s}\n",
		time.Now().Unix(), action, SafeName(sourcePC), SafeName(s.Cfg.PCName), s.snapshotCount(), restore)
	for _, entry := range entries {
		// On a PC several people play on, the note is only for the account synced.
		if entry.IsDir() && entry.Name() != "SavedVariables" && (!s.OnlyMine() || strings.EqualFold(entry.Name(), s.Cfg.Account)) {
			sv := filepath.Join(accountRoot, entry.Name(), "SavedVariables")
			if os.MkdirAll(sv, 0o755) == nil {
				os.WriteFile(filepath.Join(sv, AddonName+".lua"), []byte(body), 0o644)
			}
		}
	}
}

// ---------------------------------------------------------------- backup and restore

func (s *Session) doBackup(p *picture) error {
	if err := s.requireGameClosed(false); err != nil {
		return err
	}
	var err error
	if p == nil {
		if p, err = s.look(s.Opt); err != nil {
			return err
		}
	}
	if p.empty() {
		return errf("No settings found in %s. Start the game once on this PC first.", s.WtfDir())
	}
	files, digest := p.files, p.digest
	target, err := s.writeSnapshot(p, s.SnapshotDir(), s.Opt)
	if err != nil {
		return err
	}
	if s.AfterSnapshot != nil {
		s.AfterSnapshot()
	}
	// Make sure the copy is a consistent picture: nothing changed and the game didn't start meanwhile.
	problem := ""
	if name, err := s.FindGameProcess(s.Cfg.WowDir); err != nil {
		problem = err.Error()
	} else if name != "" {
		problem = "WoW started during the backup"
	} else if again, err := s.look(s.Opt); err != nil {
		problem = err.Error()
	} else if again.digest != digest {
		problem = "Your settings changed during the backup"
	}
	if problem != "" {
		os.Remove(target)
		return errf("%s, so that backup was thrown away. Nothing else was changed; try again with the game closed.", problem)
	}
	thinOut(s.SnapshotDir(), s.Opt.Every)
	prune(s.SnapshotDir(), s.Opt.Keep, s.latestSnapshot())
	if err := s.saveState(digest, filepath.Base(target)); err != nil {
		return err
	}
	s.keepLocalCopy(target)
	s.copyToExtra(target)
	if s.sharing {
		s.writeStatus("restore", s.loadState().RestoredFrom)
	} else {
		s.writeStatus("backup", s.Cfg.PCName)
	}
	info, _ := os.Stat(target)
	where := ""
	if !s.usesWebDAV() {
		where = " -> " + target
	}
	extra := ""
	if len(p.config) > 0 {
		extra = fmt.Sprintf(" and %d graphics/sound settings", len(p.config))
	}
	s.say("Backed up %d files%s (%s) at %s%s", len(files), extra, HumanSize(info.Size()), WhenText(time.Now().Unix()), where)
	return nil
}

// checkArchive returns every file in a backup after refusing anything that could land outside
// the game's settings. Reading each entry in full also proves the backup is undamaged.
func checkArchive(zr *zip.ReadCloser, snapshotName string) ([]*zip.File, error) {
	var entries []*zip.File
	seen := map[string]bool{}
	for _, f := range zr.File {
		if f.Name == ManifestName || strings.HasSuffix(f.Name, "/") {
			continue
		}
		name := f.Name
		lower := strings.ToLower(name)
		if seen[lower] {
			return nil, errf("The backup %s lists the same file twice; not restoring it.", snapshotName)
		}
		seen[lower] = true
		parts := strings.Split(name, "/")
		bad := len(parts) < 2 || (parts[0] != "WTF" && parts[0] != "AddOns") ||
			strings.ContainsAny(name, "\\:\x00") || strings.HasPrefix(name, "/")
		for _, part := range parts {
			bad = bad || part == "" || part == "." || part == ".."
		}
		if bad {
			return nil, errf("The backup %s contains an unexpected path (%q); not restoring it.", snapshotName, name)
		}
		rc, err := f.Open()
		if err == nil {
			_, err = io.Copy(io.Discard, rc)
			rc.Close()
		}
		if err != nil {
			return nil, errf("The backup %s is damaged or still downloading. Try again shortly.", snapshotName)
		}
		entries = append(entries, f)
	}
	return entries, nil
}

func inside(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) &&
		!filepath.IsAbs(rel)
}

func (s *Session) doRestore(snapshot string) error {
	if err := s.requireGameClosed(false); err != nil {
		return err
	}
	base := filepath.Base(snapshot)
	manifest, err := ReadManifest(snapshot)
	if err != nil {
		return err
	}
	zr, err := zip.OpenReader(snapshot)
	if err != nil {
		return errf("The backup %s is damaged or still downloading. Try again shortly.", base)
	}
	defer zr.Close()
	entries, err := checkArchive(zr, base)
	if err != nil {
		return err
	}
	snapRoots := map[string]bool{}
	manifestRoots := manifest.Roots
	if len(manifestRoots) == 0 {
		manifestRoots = []string{"WTF"}
	}
	for _, r := range s.roots(s.Opt) {
		for _, name := range manifestRoots {
			if name == r.Name {
				snapRoots[name] = true
			}
		}
	}
	var chosen []*zip.File
	for _, f := range entries {
		if snapRoots[strings.SplitN(f.Name, "/", 2)[0]] && !skipped(f.Name, s.Opt) && s.inScope(f.Name) &&
			!(IsKeybindFile(f.Name) && f.UncompressedSize64 == 0) { // an empty one never replaces real keybindings
			chosen = append(chosen, f)
		}
	}
	// Graphics and sound settings: only the kinds the backup was made with that are also on here.
	configValues, configMadeWith, err := backupConfig(manifest, entries)
	if err != nil {
		return errf("The backup %s is damaged or still downloading. Try again shortly.", base)
	}
	applyKinds := map[string]bool{}
	for kind, on := range configKinds(s.eff(s.Opt)) {
		if !on || !configMadeWith[kind] {
			continue
		}
		for name := range configValues {
			if ConfigKind(name) == kind {
				applyKinds[kind] = true // never wipe a kind the backup holds nothing of
				break
			}
		}
	}
	if len(chosen) == 0 && len(applyKinds) == 0 {
		if s.OnlyMine() && manifest.Account != "" && !strings.EqualFold(manifest.Account, s.Cfg.Account) {
			return errf("The backup %s holds the WoW account %s, but this PC syncs only %s. Nothing was restored. "+
				"Check which account is yours in Settings.", base, manifest.Account, s.Cfg.Account)
		}
		if s.OnlyMine() {
			return errf("The backup %s has no settings of the WoW account %s in it. Nothing was restored. "+
				"Check which account is yours in Settings.", base, s.Cfg.Account)
		}
		return errf("The backup %s has no settings in it; not restoring it.", base)
	}
	mine := filepath.Base(s.Cfg.WowDir)
	if flavorFolder.MatchString(manifest.Game) && flavorFolder.MatchString(mine) && !strings.EqualFold(manifest.Game, mine) {
		answer, err := s.Ask(fmt.Sprintf("This backup was made from a different version of the game (%s) than the "+
			"game folder on this PC (%s). Restoring it here may be a mistake.", manifest.Game, mine),
			[]Choice{{"cancel", "Don't restore (check the game folder in Settings)"},
				{"go", fmt.Sprintf("Restore into %s anyway", mine)}})
		if err != nil {
			return err
		}
		if answer != "go" {
			return errf("Nothing was restored.")
		}
	}

	currentPicture, err := s.look(s.Opt)
	if err != nil {
		return err
	}
	current := currentPicture.files
	// What the restore would do, worked out before anything is touched.
	made := madeWith(manifest)
	wanted := map[string]bool{}
	crcs := map[string]uint32{}
	var chosenNames []string
	for _, f := range chosen {
		wanted[f.Name] = true
		crcs[f.Name] = f.CRC32
		chosenNames = append(chosenNames, f.Name)
	}
	var removals []string
	for _, arc := range sortedKeys(current) {
		if !made[Category(arc)] {
			continue // the backup was made without this kind of file; leave this PC's alone
		}
		if manifest.Account != "" && !inAccount(arc, manifest.Account) {
			continue // the backup holds only one account's settings; leave everything else alone
		}
		if leftOutAddon(arc, manifest.Addons) {
			continue // the backup was made with only some addons; leave the others alone
		}
		if IsKeybindFile(arc) {
			continue // keybindings are never removed: a backup without them would leave none
		}
		if snapRoots[strings.SplitN(arc, "/", 2)[0]] && !wanted[arc] {
			removals = append(removals, arc)
		}
	}
	plan := s.planRestore(manifest, chosenNames, crcs, current, removals)
	for _, f := range entries {
		lower := strings.ToLower(f.Name)
		switch {
		case strings.HasSuffix(lower, ".bak") || strings.HasSuffix(lower, ".old"):
			plan.oldLeft++
		case Category(f.Name) == "include_game_caches" && !wanted[f.Name] && s.inScope(f.Name):
			plan.cachesLeft++
		}
	}
	for _, f := range chosen {
		if Category(f.Name) == "include_addon_list" {
			theirs, _ := readZipFile(f)
			mine, _ := os.ReadFile(current[f.Name])
			plan.addonList = append(plan.addonList, addonListChanges(f.Name, string(mine), theirs)...)
		}
	}
	if s.DryRun {
		changes := map[string]int{}
		if len(applyKinds) > 0 {
			mineValues, err := s.configValues(s.Opt)
			if err != nil {
				return err
			}
			for kind := range applyKinds {
				changes[kind] = configDifferences(configValues, mineValues, kind)
			}
		}
		s.sayPlan(manifest, plan, changes)
		return nil
	}
	if s.askIfNewer && len(plan.newer) > 0 {
		if err := s.newerQuestion(manifest, plan); err != nil {
			return err
		}
	}
	if _, err := s.copyWholeWTF(); err != nil {
		return errf("Couldn't save a full copy of your WTF folder first (%v), so nothing was restored.", err)
	}
	if !currentPicture.empty() { // keep a local copy of what is about to be replaced
		saved, err := s.writeSnapshot(currentPicture, s.LocalBackups(), s.Opt)
		if err != nil {
			return errf("Couldn't save this PC's current settings first (%v), so nothing was restored.", err)
		}
		check, err := zip.OpenReader(saved)
		if err != nil || len(check.File) != len(current)+1 {
			return errf("Couldn't save this PC's current settings first, so nothing was restored.")
		}
		_, err = checkArchive(check, filepath.Base(saved))
		check.Close()
		if err != nil {
			return errf("Couldn't save this PC's current settings first, so nothing was restored.")
		}
		prune(s.LocalBackups(), 5, snapshot)
		s.say("Saved this PC's current settings first -> %s", saved)
	}
	if s.AfterSnapshot != nil {
		s.AfterSnapshot()
	}

	// Last look before touching the game's files.
	if err := s.requireGameClosed(false); err != nil {
		return err
	}

	var leftAlone, damaged []string
	for _, f := range chosen {
		parts := strings.SplitN(f.Name, "/", 2)
		rootDir := s.rootDir(parts[0])
		dest := filepath.Join(rootDir, filepath.FromSlash(parts[1]))
		if !inside(rootDir, dest) {
			return errf("The backup %s contains an unexpected path (%q); stopped.", base, f.Name)
		}
		tmp := dest + ".syncforever-tmp"
		if err := s.extract(f, dest, tmp); err != nil {
			if _, isSync := err.(*SyncError); isSync || !isOSError(err) {
				return err
			}
			os.Remove(tmp)
			leftAlone = append(leftAlone, f.Name)
			continue
		}
		// Read the file back from where it landed and compare it with the backup.
		info, err := os.Stat(dest)
		crc, crcErr := fileCRC(dest)
		if err != nil || crcErr != nil || uint64(info.Size()) != f.UncompressedSize64 || crc != f.CRC32 {
			damaged = append(damaged, f.Name)
		}
		os.Chtimes(dest, f.Modified, f.Modified)
	}
	configChanged := 0
	if len(applyKinds) > 0 && len(damaged) == 0 {
		configChanged, err = s.mergeConfig(configValues, applyKinds)
		if err != nil {
			if !isOSError(err) {
				return err
			}
			leftAlone = append(leftAlone, ConfigArc)
		}
	}
	if len(damaged) > 0 {
		return errf("%d file(s) did not arrive intact in %s (first: %s). Your previous settings were saved before "+
			"the restore; use Undo in 'Restore a backup...' (or the undo command) to put them back, then check the disk.",
			len(damaged), filepath.Dir(s.WtfDir()), damaged[0])
	}
	// Remove what the backup doesn't have only after everything new is safely in place.
	for _, arc := range removals {
		if isReadOnly(current[arc]) || os.Remove(current[arc]) != nil {
			leftAlone = append(leftAlone, arc)
		}
	}
	after, err := s.look(s.Opt)
	if err != nil {
		return err
	}
	st := s.loadState()
	st.RestoredAt, st.RestoredFrom, st.RestoredBackup = time.Now().Unix(), manifest.PC, manifest.Time
	writeJSON(s.stateFile(), st)
	if err := s.saveState(after.digest, base); err != nil {
		return err
	}
	s.writeStatus("restore", manifest.PC)
	for _, line := range plan.addonList {
		s.say("  Addon now %s", line)
	}
	skippedWanted := 0
	for _, name := range leftAlone {
		if wanted[name] {
			skippedWanted++
		}
	}
	s.say("Restored %d files from %s's backup of %s (%s), each checked after copying.", len(chosen)-skippedWanted,
		manifest.PC, WhenText(manifest.Time), HumanAge(manifest.Time))
	if len(applyKinds) > 0 {
		var names []string
		for _, kind := range []string{"graphics", "sound"} {
			if applyKinds[kind] {
				names = append(names, kind)
			}
		}
		if configChanged == 0 {
			s.say("  %s settings: already the same.", capitalize(strings.Join(names, " and ")))
		} else {
			s.say("  %s settings: %d changed in Config.wtf (account, realm and hardware choices kept).",
				capitalize(strings.Join(names, " and ")), configChanged)
		}
	}
	for _, r := range s.roots(s.Opt) {
		if !snapRoots[r.Name] {
			continue
		}
		for _, f := range chosen {
			if strings.HasPrefix(f.Name, r.Name+"/") {
				kind := "Settings"
				if r.Name == "AddOns" {
					kind = "Addons"
				}
				s.say("  %s restored into: %s", kind, r.Dir)
				break
			}
		}
	}
	if len(leftAlone) > 0 {
		sort.Strings(leftAlone)
		shown := leftAlone
		more := ""
		if len(shown) > 5 {
			shown, more = shown[:5], "..."
		}
		s.say("Left %d file(s) alone because they are read-only or in use: %s%s", len(leftAlone), strings.Join(shown, ", "), more)
	}
	return nil
}

func isOSError(err error) bool {
	switch err.(type) {
	case *os.PathError, *os.LinkError, *os.SyscallError:
		return true
	}
	return false
}

// extract writes one backup entry next to its destination and then swaps it in.
func (s *Session) extract(f *zip.File, dest, tmp string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	rc, err := f.Open()
	if err != nil {
		return errf("The backup entry %s can't be read.", f.Name)
	}
	defer rc.Close()
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if s.CopyHook != nil {
		_, err = s.CopyHook(f.Name, out, rc)
	} else {
		_, err = io.Copy(out, rc)
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && isReadOnly(dest) {
		err = &os.PathError{Op: "replace", Path: dest, Err: os.ErrPermission} // read-only on purpose
	}
	if err == nil {
		err = os.Rename(tmp, dest)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

func capitalize(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}
