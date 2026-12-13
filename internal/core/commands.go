package core

import (
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// OpenSession loads this PC's setup and the shared options, fetching from the NAS if one is used.
func (a *App) OpenSession(needAll bool) (*Session, error) {
	cfg := a.LoadConfig()
	if cfg == nil {
		return nil, errf("Not set up on this PC yet. Open SyncForever and fill in Settings (or run: setup).")
	}
	s := &Session{App: a, Cfg: *cfg}
	if s.usesWebDAV() {
		if err := s.remotePull(needAll); err != nil {
			return nil, err
		}
	}
	s.Opt, _ = loadOptions(s.optionsFile())
	return s, nil
}

// Close uploads anything new to the NAS, if one is used.
func (s *Session) Close() error {
	if s.usesWebDAV() {
		return s.remotePush()
	}
	return nil
}

// checkFolders makes sure the places SyncForever reads from and restores into are really there.
// Without this, a moved game or an unplugged drive would make a restore build a fresh settings
// folder in the wrong place.
func (s *Session) checkFolders() error {
	const hint = "Nothing was changed. Was the game moved or a drive unplugged? Choose the folder again in Settings."
	wow := s.Cfg.WowDir
	if !isDir(wow) {
		return errf("The game folder is missing: %s\n%s", wow, hint)
	}
	if !LooksLikeGameFolder(wow) {
		return errf("This doesn't look like a WoW game folder any more: %s\n%s", wow, hint)
	}
	if s.Cfg.WtfDir != "" && !isDir(s.Cfg.WtfDir) {
		return errf("The settings (WTF) folder chosen in Settings is missing: %s\n%s", s.Cfg.WtfDir, hint)
	}
	if s.Cfg.AddonsDir != "" && !isDir(s.Cfg.AddonsDir) {
		return errf("The addons folder chosen in Settings is missing: %s\n%s", s.Cfg.AddonsDir, hint)
	}
	return nil
}

func (s *Session) newestWrite() time.Time {
	var newest time.Time
	for _, r := range s.roots(s.Opt) {
		filepath.WalkDir(r.Dir, func(_ string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if info, err := d.Info(); err == nil && info.ModTime().After(newest) {
				newest = info.ModTime()
			}
			return nil
		})
	}
	return newest
}

// requireGameClosed refuses to go on while WoW is running. There is deliberately no way to override this.
func (s *Session) requireGameClosed(settle bool) error {
	if err := s.checkFolders(); err != nil {
		return err
	}
	name, err := s.FindGameProcess(s.Cfg.WowDir)
	if err != nil {
		return err
	}
	if name != "" {
		return errf("WoW is running (%s). Nothing was synced. Close the game first - it rewrites "+
			"its settings when it exits, so syncing now could lose or mix up your settings.", name)
	}
	if !settle || s.Settle <= 0 {
		return nil
	}
	// The game writes its settings as it exits; give a just-closed game time to finish.
	waited := 0
	for ; waited < 30; waited++ {
		age := time.Since(s.newestWrite())
		if age < 0 || age >= s.Settle {
			break
		}
		if waited == 0 {
			s.say("Settings were saved a moment ago; waiting for them to settle...")
		}
		time.Sleep(time.Second)
	}
	if waited > 0 {
		if name, err := s.FindGameProcess(s.Cfg.WowDir); err != nil || name != "" {
			return errf("WoW started while waiting. Nothing was synced.")
		}
	}
	return nil
}

// changedSince judges whether this PC's settings were really edited since the last sync when
// the fingerprint can't simply be compared: an option was switched since, or the last sync was
// made by an older version that kept Config.wtf as a whole file. known is false when it can't tell.
func (s *Session) changedSince(st state) (changed, known bool, err error) {
	old := optionsFromMap(st.Opts, s.Opt)
	old.Addons = st.Addons
	// Before they were parts of their own, the list of addons came with addon settings, and the
	// game's caches with WoW settings.
	if _, ok := st.Opts["include_addon_list"]; !ok {
		old.AddonList = old.AddonSettings && len(old.Addons) == 0
	}
	if _, ok := st.Opts["include_game_caches"]; !ok {
		old.GameCaches = old.GameSettings
	}
	_, legacy := st.Opts[legacyConfigKey]
	_, current := st.Opts["include_graphics"]
	legacy = legacy && !current
	if sameSwitches(old, s.Opt) && !(legacy && old.Graphics) {
		return false, false, nil
	}
	p, err := s.look(old)
	if err != nil {
		return false, false, err
	}
	digest := p.digest
	if legacy {
		files := p.files
		if old.Graphics {
			files = map[string]string{}
			for arc, path := range p.files {
				files[arc] = path
			}
			if isFile(s.configFile()) {
				files[ConfigArc] = s.configFile()
			}
		}
		digest = ""
		if len(files) > 0 {
			if digest, err = stateHash(files, nil); err != nil {
				return false, false, err
			}
		}
	}
	return digest != "" && digest != st.LastHash, true, nil
}

// sameSwitches reports whether two sets of options sync the same kinds of files.
func sameSwitches(a, b Options) bool {
	if !sameAddons(a.Addons, b.Addons) {
		return false
	}
	a.Keep, b.Keep, a.Main, b.Main, a.Addons, b.Addons, a.Every, b.Every = 0, 0, "", "", nil, nil, "", ""
	a.Pace, b.Pace = "", ""
	return reflect.DeepEqual(a, b)
}

// Sync backs up or restores, whichever is needed. prefer ("cloud" or "local") answers the
// question of which side wins when both changed; empty means ask.
func (s *Session) Sync(prefer string) error {
	if err := s.requireGameClosed(true); err != nil {
		return err
	}
	st := s.loadState()
	now, err := s.look(s.Opt)
	if err != nil {
		return err
	}
	digest := now.digest
	latest := s.latestSnapshot()
	if s.Opt.Main != "" {
		return s.syncWithMain(st, now, latest)
	}

	needsBackup := digest != "" && digest != st.LastHash
	localChanged := needsBackup
	if needsBackup && st.Opts != nil {
		if changed, known, err := s.changedSince(st); err != nil {
			return err
		} else if known {
			localChanged = changed
		}
	}
	cloudChanged := latest != "" && filepath.Base(latest) != st.LastSnapshot

	switch {
	case cloudChanged:
		manifest, err := ReadManifest(latest)
		if err != nil {
			return err
		}
		if digest != "" && manifest.Hash == digest {
			if err := s.saveState(digest, filepath.Base(latest)); err != nil {
				return err
			}
			s.say("Already up to date.")
			return nil
		}
		if !localChanged {
			return s.doRestore(latest)
		}
		choice := prefer
		if due, next := s.backupDue(time.Now()); s.Auto && choice == "" && !due {
			// Changes held back on this PC and new ones in the cloud: don't interrupt the player
			// now; they choose when this PC's next backup is due, or with Sync now.
			s.say("Another PC backed up changes, and this PC has changes of its own that aren't backed up yet. "+
				"You'll be asked which to keep when this PC's next backup is due (%s), or use Sync now.", next)
			return nil
		}
		if choice == "" {
			choice, err = s.Ask(fmt.Sprintf("Both this PC and the cloud have changes. The newest cloud backup is from "+
				"%s, made %s (%s).", manifest.PC, WhenText(manifest.Time), HumanAge(manifest.Time)),
				[]Choice{{"cloud", "Use the cloud backup (this PC's settings are saved locally first)"},
					{"local", "Keep this PC's settings and upload them as the newest backup"},
					{"skip", "Do nothing for now"}})
			if err != nil {
				return err
			}
		}
		switch choice {
		case "cloud":
			return s.doRestore(latest)
		case "local":
			return s.doBackup(now)
		}
		s.say("Nothing changed.")
	case needsBackup:
		if due, next := s.backupDue(time.Now()); s.Auto && !due {
			return s.heldBack(next)
		}
		return s.doBackup(now)
	case digest == "" && latest == "":
		return errf("Nothing to sync yet: no settings on this PC and no backups in the cloud folder. " +
			"Start the game once, close it, then run sync again.")
	default:
		s.say("Already up to date.")
	}
	return nil
}

// syncWithMain syncs when one PC is the main PC. The main PC only ever backs up: its settings
// are the ones every PC gets. Every other PC only ever takes the main PC's newest backup; its
// own changes stay on it, and are replaced as soon as the main PC has something new.
func (s *Session) syncWithMain(st state, now *picture, latest string) error {
	main, digest := s.Opt.Main, now.digest
	var manifest *Manifest
	if latest != "" {
		m, err := ReadManifest(latest)
		if err != nil {
			return err
		}
		manifest = m
	}
	if s.IsMain() {
		switch {
		case digest == "":
			return errf("No settings found in %s. Start the game once on this PC first.", s.WtfDir())
		case manifest != nil && manifest.Hash == digest:
			if err := s.saveState(digest, filepath.Base(latest)); err != nil {
				return err
			}
			s.say("Already up to date. This is the main PC, so your other PCs take their settings from it.")
			return nil
		}
		if due, next := s.backupDue(time.Now()); s.Auto && !due {
			return s.heldBack(next)
		}
		return s.doBackup(now)
	}
	switch {
	case latest == "":
		s.say("%s is the main PC and hasn't made a backup yet. Sync on %s first; this PC gets its settings after that.", main, main)
		return nil
	case digest != "" && manifest.Hash == digest:
		if err := s.saveState(digest, filepath.Base(latest)); err != nil {
			return err
		}
		s.say("Already up to date with %s, the main PC.", manifest.PC)
		return nil
	case filepath.Base(latest) != st.LastSnapshot:
		s.say("Bringing in the settings of %s, the main PC.", manifest.PC)
		return s.doRestore(latest)
	}
	if digest != "" && digest != st.LastHash {
		s.say("This PC takes its settings from %s, the main PC, so the changes made here stay on this PC and "+
			"aren't shared. They are replaced when %s next has new settings.", manifest.PC, manifest.PC)
		return nil
	}
	s.say("Already up to date with %s, the main PC.", manifest.PC)
	return nil
}

// notMain refuses to share this PC's settings when another PC is the main PC.
func (s *Session) notMain() error {
	return errf("%s is the main PC, so only its settings are shared and this PC's aren't uploaded. To share this "+
		"PC's settings, make it the main PC (set main this) or turn off the main PC (set main none).", s.Opt.Main)
}

// Backup uploads this PC's settings as a new backup.
func (s *Session) Backup() error {
	if s.Follows() {
		return s.notMain()
	}
	if err := s.requireGameClosed(true); err != nil {
		return err
	}
	return s.doBackup(nil)
}

// BackupInfo describes one backup that can be restored.
type BackupInfo struct {
	Path  string   `json:"path"`
	Label string   `json:"label"`
	When  string   `json:"when"`
	Time  int64    `json:"-"` // when it was made, in seconds since 1970
	Age   string   `json:"age"`
	PC    string   `json:"pc"`
	Size  string   `json:"size"`
	Files int      `json:"files"`
	Undo  bool     `json:"undo"`
	Main  bool     `json:"main"`  // made by the main PC
	Local bool     `json:"local"` // a copy kept on this PC that is no longer in the cloud
	Parts []string `json:"parts"` // what it holds that is switched on here, by 'set' name
}

// RestoreChoices lists what can be restored: the newest 15 backups, newest first, then the
// safety copies made before earlier restores.
func (s *Session) RestoreChoices() ([]BackupInfo, error) {
	var list []BackupInfo
	snaps := s.ListSnapshots()
	if len(snaps) > 15 {
		snaps = snaps[len(snaps)-15:]
	}
	for i := len(snaps) - 1; i >= 0; i-- {
		m, err := ReadManifest(snaps[i])
		if err != nil {
			return nil, err
		}
		info, _ := os.Stat(snaps[i])
		size := HumanSize(info.Size())
		isMain := samePC(pcOfName(snaps[i]), s.Opt.Main)
		from := m.PC
		if isMain {
			from += " (the main PC)"
		}
		list = append(list, BackupInfo{Path: snaps[i], When: LongWhen(m.Time), Time: m.Time, Age: HumanAge(m.Time), PC: m.PC,
			Size: size, Files: m.Files, Parts: s.offeredParts(m), Main: isMain,
			Label: fmt.Sprintf("%s  -  %s, from %s, %s", LongWhen(m.Time), HumanAge(m.Time), from, size)})
	}
	inCloud := map[string]bool{}
	for _, snap := range s.ListSnapshots() {
		inCloud[filepath.Base(snap)] = true
	}
	if s.remote != nil {
		for name := range s.remote.names {
			inCloud[name] = true
		}
	}
	copies := s.LocalCopyList()
	for i := len(copies) - 1; i >= 0; i-- {
		if inCloud[filepath.Base(copies[i])] {
			continue // the same backup is in the list already
		}
		m, err := ReadManifest(copies[i])
		if err != nil {
			continue
		}
		info, _ := os.Stat(copies[i])
		list = append(list, BackupInfo{Path: copies[i], When: LongWhen(m.Time), Time: m.Time, Age: HumanAge(m.Time), PC: m.PC,
			Size: HumanSize(info.Size()), Files: m.Files, Local: true, Parts: s.offeredParts(m),
			Label: fmt.Sprintf("%s  -  %s, kept on this PC only, %s", LongWhen(m.Time), HumanAge(m.Time), HumanSize(info.Size()))})
	}
	undo := s.LocalBackupList()
	for i := len(undo) - 1; i >= 0; i-- {
		m, err := ReadManifest(undo[i])
		if err != nil {
			continue
		}
		info, _ := os.Stat(undo[i])
		list = append(list, BackupInfo{Path: undo[i], When: LongWhen(m.Time), Time: m.Time, Age: HumanAge(m.Time), PC: m.PC,
			Size: HumanSize(info.Size()), Files: m.Files, Undo: true, Parts: s.offeredParts(m),
			Label: fmt.Sprintf("Undo: this PC's settings from before a restore on %s (%s)", LongWhen(m.Time), HumanAge(m.Time))})
	}
	return list, nil
}

// restoreAndShare is a restore the player asked for: it asks before replacing files changed after
// the backup was made, and then shares the result with the other PCs.
func (s *Session) restoreAndShare(chosen, latest string) error {
	s.askIfNewer = true
	defer func() { s.askIfNewer = false }()
	if len(s.Only) > 0 || len(s.OnlyAddons) > 0 {
		return s.restoreParts(chosen)
	}
	if err := s.doRestore(chosen); err != nil || s.DryRun {
		return err
	}
	if s.Follows() {
		s.keepUntilMainChanges()
		return nil
	}
	if chosen != latest {
		// These settings are now the ones wanted everywhere, so make them the newest backup.
		s.say("Saving these settings as the newest backup so your other PCs get them too.")
		return s.shareRestore()
	}
	return nil
}

// shareRestore backs up what a restore put on this PC, so the other PCs get it too. The note the
// in-game addon shows still says a restore happened.
func (s *Session) shareRestore() error {
	s.sharing = true
	defer func() { s.sharing = false }()
	return s.doBackup(nil)
}

// latestSnapshot is the newest backup this PC goes by: with a main PC, the main PC's newest.
func (s *Session) latestSnapshot() string { return newestFrom(s.ListSnapshots(), s.Opt.Main) }

// keepUntilMainChanges is for a PC that follows the main PC, after the player put other
// settings on it: they stay until the main PC has new settings, instead of being replaced at
// the next sync.
func (s *Session) keepUntilMainChanges() {
	latest := s.latestSnapshot()
	now, err := s.look(s.Opt)
	if err != nil || latest == "" {
		return
	}
	s.saveState(now.digest, filepath.Base(latest))
	s.say("This PC takes its settings from %s, the main PC, so this isn't shared with your other PCs. "+
		"It stays until %s next has new settings.", s.Opt.Main, s.Opt.Main)
}

// NewerBackupWaiting reports whether another PC has made a backup this PC hasn't seen yet.
// It only looks at names, so it is cheap enough to ask every few minutes.
func (s *Session) NewerBackupWaiting() bool {
	latest := s.latestSnapshot()
	return latest != "" && filepath.Base(latest) != s.loadState().LastSnapshot
}

func (s *Session) noBackups() error {
	return errf("No backups found in %s. If you just set up a new PC, wait for your cloud drive app "+
		"to finish syncing.", s.StorageLabel())
}

// Restore replaces this PC's settings with the newest backup, or with one the player picks.
func (s *Session) Restore(pick bool) error {
	if err := s.requireGameClosed(true); err != nil {
		return err
	}
	latest := s.latestSnapshot()
	if !pick {
		if latest == "" {
			return s.noBackups()
		}
		return s.restoreAndShare(latest, latest)
	}
	list, err := s.RestoreChoices()
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return s.noBackups()
	}
	choices := make([]Choice, len(list))
	for i, item := range list {
		choices[i] = Choice{item.Path, item.Label}
	}
	chosen, err := s.Ask(fmt.Sprintf("Which backup do you want to restore into %s?", s.WtfDir()), choices)
	if err != nil {
		return err
	}
	return s.RestoreFrom(chosen)
}

// restoreParts restores only the kinds listed in s.Only (all of them if none are listed), and of
// the addons only those in s.OnlyAddons (all if none are), and leaves everything else on this PC
// as it is. The mix is new, so it then becomes the newest backup for the other PCs.
func (s *Session) restoreParts(chosen string) error {
	manifest, err := ReadManifest(chosen)
	if err != nil {
		return err
	}
	inBackup := map[string]bool{}
	for _, name := range BackupKinds(manifest) {
		inBackup[name] = true
	}
	only := s.Only
	if len(only) == 0 {
		only = s.partsHere(manifest)
	}
	addons, err := CheckAddons(s.OnlyAddons)
	if err != nil {
		return err
	}
	for _, name := range addons {
		if !addonCovered(name, s.Opt.Addons) {
			return errf("%s isn't among the addons you sync, so it can't be restored. Nothing was restored.", name)
		}
	}
	flags := map[string]bool{}
	for _, key := range optionKeys {
		flags[key] = false
	}
	var names []string
	for _, name := range only {
		name = strings.ToLower(strings.TrimSpace(name))
		if alias, ok := optionAliases[name]; ok {
			name = alias
		}
		key, ok := optionKeys[name]
		switch {
		case !ok:
			return errf("There is no part called %q. Use: %s", name, strings.Join(OptionNames, ", "))
		case s.OnlyMine() && SharedPart(name):
			return errf("%s is shared by everyone on this PC, so it isn't synced while SyncForever syncs only your "+
				"WoW account (%s).", capitalize(OptionLabel[name]), s.Cfg.Account)
		case !s.Opt.Get(name) && !OptInPart(name):
			return errf("%s is switched off, so it can't be restored. Switch it on first.", capitalize(OptionLabel[name]))
		case !inBackup[name]:
			return errf("That backup has no %s in it. Nothing was restored.", OptionLabel[name])
		}
		if !flags[key] {
			names = append(names, OptionLabel[name])
		}
		flags[key] = true
	}
	full := s.Opt
	pick := full.Addons
	if len(addons) > 0 {
		pick = addons
	}
	s.Opt = optionsFromMap(flags, Options{Keep: full.Keep, Main: full.Main, Addons: pick})
	if len(s.Only) > 0 {
		if !s.DryRun {
			s.say("Restoring only: %s.", strings.Join(names, ", "))
		}
	}
	if len(addons) > 0 {
		s.say("Restoring only these addons: %s. Other addons stay as they are on this PC.", strings.Join(addons, ", "))
	}
	err = s.doRestore(chosen)
	s.Opt = full
	if err != nil || s.DryRun {
		return err
	}
	if s.Follows() {
		s.keepUntilMainChanges()
		return nil
	}
	// Until the mix is backed up, this PC no longer matches any backup as a whole.
	st := s.loadState()
	writeJSON(s.stateFile(), state{LastSnapshot: st.LastSnapshot, Opts: s.Opt.Map(), Addons: s.Opt.Addons,
		RestoredAt: st.RestoredAt, RestoredFrom: st.RestoredFrom, RestoredBackup: st.RestoredBackup})
	s.say("Saving this PC's settings as the newest backup so your other PCs get the same mix.")
	return s.shareRestore()
}

// offeredParts lists the parts a restore of a backup can put back: the ones switched on here,
// and the ones that are off unless chosen (the list of addons that are on, the game's caches).
func (s *Session) offeredParts(m *Manifest) []string {
	out := []string{}
	for _, name := range BackupKinds(m) {
		if s.eff(s.Opt).Get(name) || OptInPart(name) {
			out = append(out, name)
		}
	}
	return out
}

// partsHere lists what a backup holds that is also switched on on this PC.
func (s *Session) partsHere(m *Manifest) []string {
	out := []string{}
	for _, name := range BackupKinds(m) {
		if s.eff(s.Opt).Get(name) {
			out = append(out, name)
		}
	}
	return out
}

// BackupKinds lists the parts (by their 'set' names) a backup holds.
func BackupKinds(m *Manifest) []string {
	has := map[string]bool{"addon-settings": true, "game-settings": true}
	for name, key := range optionKeys {
		if value, ok := m.Opts[key]; ok {
			has[name] = value
		}
	}
	if _, ok := m.Opts["include_graphics"]; !ok {
		has["graphics"], has["sound"] = m.Opts[legacyConfigKey], m.Opts[legacyConfigKey]
	}
	// Before they were parts of their own, the list of addons came with addon settings, and the
	// game's caches with WoW settings.
	if _, ok := m.Opts["include_addon_list"]; !ok {
		has["addon-list"] = has["addon-settings"] && len(m.Addons) == 0
	}
	if _, ok := m.Opts["include_game_caches"]; !ok {
		has["game-caches"] = has["game-settings"]
	}
	for _, root := range m.Roots {
		if root == "AddOns" {
			has["addon-files"] = true
		}
	}
	var out []string
	for _, name := range OptionNames {
		if has[name] {
			out = append(out, name)
		}
	}
	return out
}

// RestoreFrom restores one particular backup; it must be one of RestoreChoices.
func (s *Session) RestoreFrom(path string) error {
	if err := s.requireGameClosed(true); err != nil {
		return err
	}
	known := false
	for _, candidate := range append(append(s.ListSnapshots(), s.LocalBackupList()...), s.LocalCopyList()...) {
		known = known || candidate == path
	}
	if !known {
		return errf("That backup isn't there any more. Nothing was restored.")
	}
	return s.restoreAndShare(path, s.latestSnapshot())
}

// Undo puts back this PC's settings from before the last restore.
func (s *Session) Undo() error {
	if err := s.requireGameClosed(true); err != nil {
		return err
	}
	undo := s.LocalBackupList()
	if len(undo) == 0 {
		return errf("There is nothing to undo: no restore has replaced settings on this PC yet.")
	}
	return s.restoreAndShare(undo[len(undo)-1], "")
}

// List prints the backups.
func (s *Session) List() error {
	snaps := s.ListSnapshots()
	if len(snaps) == 0 {
		s.say("No backups yet in %s", s.StorageLabel())
		return nil
	}
	var total int64
	for i := len(snaps) - 1; i >= 0; i-- {
		m, err := ReadManifest(snaps[i])
		if err != nil {
			return err
		}
		info, _ := os.Stat(snaps[i])
		total += info.Size()
		s.say("%s  %-20s %5d files  %10s", WhenText(m.Time), m.PC, m.Files, HumanSize(info.Size()))
	}
	s.say("%d backups, %s in total (keeping the newest %d).", len(snaps), HumanSize(total), s.Opt.Keep)
	s.sayLocalCopies()
	return nil
}

// sayLocalCopies tells how many of its own backups this PC keeps on itself.
func (s *Session) sayLocalCopies() {
	copies := s.LocalCopyList()
	if s.Cfg.LocalKeep < 1 && len(copies) == 0 {
		s.say("Copies on this PC: none (set keep-local 7 keeps the newest 7 of this PC's backups here too).")
		return
	}
	var total int64
	for _, c := range copies {
		if info, err := os.Stat(c); err == nil {
			total += info.Size()
		}
	}
	s.say("Copies on this PC: %d, %s (keeping the newest %d) in %s", len(copies), HumanSize(total), s.Cfg.LocalKeep, s.LocalCopies())
}

// Status is a summary of where things stand.
type Status struct {
	Files        int      `json:"files"`
	Bytes        int64    `json:"bytes"`
	Backups      int      `json:"backups"`
	LocalCopies  int      `json:"local_copies"` // this PC's own copies of its backups
	LocalKeep    int      `json:"local_keep"`
	Extra        string   `json:"extra"`  // where this PC also copies its backups, or ""
	Addons       []string `json:"addons"` // the only addons synced; empty means all
	LatestPC     string   `json:"latest_pc"`
	LatestTime   int64    `json:"latest_time"`
	LocalChanged bool     `json:"local_changed"`
	CloudChanged bool     `json:"cloud_changed"`
	GameRunning  bool     `json:"game_running"`
	Account      string   `json:"account"` // the only WoW account synced, or "" for the whole settings folder
	Main         string   `json:"main"`    // the PC all the others take their settings from, or ""
	IsMain       bool     `json:"is_main"` // this PC is the main PC
	PCs          []string `json:"pcs"`     // this PC and every PC with a backup
	Pace         string   `json:"pace"`    // how often a backup is made by itself: "", "day" or "week"
	// NextBackup words when this PC's changes are next backed up by themselves ("tomorrow"),
	// when they are being kept on the PC until then; "" otherwise.
	NextBackup string `json:"next_backup"`
}

func (s *Session) Status() (Status, error) {
	st := s.loadState()
	now, err := s.look(s.Opt)
	if err != nil {
		return Status{}, err
	}
	files := now.files
	out := Status{Files: len(files), Backups: s.snapshotCount(), GameRunning: s.GameRunning(s.Cfg.WowDir),
		LocalCopies: len(s.LocalCopyList()), LocalKeep: s.Cfg.LocalKeep, Extra: s.ExtraLabel(), Addons: s.Opt.Addons,
		Account: s.Cfg.Account, Main: s.Opt.Main, IsMain: s.IsMain(), PCs: s.KnownPCs()}
	for _, path := range files {
		if info, err := os.Stat(path); err == nil {
			out.Bytes += info.Size()
		}
	}
	digest := now.digest
	if digest != "" {
		out.LocalChanged = digest != st.LastHash
		if out.LocalChanged && st.Opts != nil {
			if changed, known, err := s.changedSince(st); err != nil {
				return Status{}, err
			} else if known {
				out.LocalChanged = changed
			}
		}
	}
	if latest := s.latestSnapshot(); latest != "" {
		m, err := ReadManifest(latest)
		if err != nil {
			return Status{}, err
		}
		out.LatestPC, out.LatestTime = m.PC, m.Time
		out.CloudChanged = filepath.Base(latest) != st.LastSnapshot
		if out.CloudChanged && digest != "" && m.Hash == digest {
			out.CloudChanged, out.LocalChanged = false, false // this PC already matches the newest backup
		}
		if out.IsMain { // the main PC never takes other settings; it has changes if its newest backup differs
			out.CloudChanged, out.LocalChanged = false, digest != "" && m.Hash != digest
		}
	} else if out.IsMain {
		out.LocalChanged = digest != ""
	}
	out.Pace = s.Opt.Pace
	if out.LocalChanged && !s.Follows() {
		if due, next := s.backupDue(time.Now()); !due {
			out.NextBackup = next
		}
	}
	return out, nil
}

func yesNo(value bool) string {
	if value {
		return "yes"
	}
	return "no"
}

func (s *Session) PrintStatus() error {
	st, err := s.Status()
	if err != nil {
		return err
	}
	s.say("Game folder : %s", s.Cfg.WowDir)
	s.say("Settings in : %s", s.WtfDir())
	s.say("Addons in   : %s", s.AddonsDir())
	s.say("Backups in  : %s", s.StorageLabel())
	if p := s.Cfg.Extra; p != nil {
		s.say("Also copied : %s (this PC's newest %d kept there)", p.Label(), p.Keep)
	}
	s.say("This PC     : %s", s.Cfg.PCName)
	if s.OnlyMine() {
		s.say("Syncing for : the WoW account %s only (other accounts, graphics, sound and installed addons stay as they are)", s.Cfg.Account)
	} else {
		s.say("Syncing for : everyone on this PC (the whole settings folder)")
	}
	switch {
	case st.IsMain:
		s.say("Main PC     : this PC. Your other PCs take their settings from it")
	case st.Main != "":
		s.say("Main PC     : %s. This PC takes its settings from it; changes made here aren't shared", st.Main)
	default:
		s.say("Main PC     : none. Changes made on any PC reach the others")
	}
	s.printOptions()
	s.say("Settings    : %d files, %s", st.Files, HumanSize(st.Bytes))
	if st.LatestPC != "" {
		s.say("Newest backup: %s (%s), from %s (%d kept)", WhenText(st.LatestTime), HumanAge(st.LatestTime),
			st.LatestPC, st.Backups)
	} else {
		s.say("Newest backup: none yet")
	}
	s.sayLocalCopies()
	s.say("Unsynced changes on this PC: %s", yesNo(st.LocalChanged))
	s.say("Newer backup waiting: %s", yesNo(st.CloudChanged))
	s.say("Game running: %s", yesNo(st.GameRunning))
	return nil
}

func onOff(value bool) string {
	if value {
		return "on"
	}
	return "off"
}

func (s *Session) printOptions() {
	var parts []string
	for _, name := range OptionNames {
		parts = append(parts, name+" "+onOff(s.Opt.Get(name)))
	}
	s.say("Syncing     : %s, keep %d", strings.Join(parts, ", "), s.Opt.Keep)
	if len(s.Opt.Addons) > 0 {
		s.say("Addons      : only %s", strings.Join(s.Opt.Addons, ", "))
	} else {
		s.say("Addons      : all of them")
	}
}

// PrintOptions explains the sync options.
func (s *Session) PrintOptions() error {
	s.printOptions()
	for _, name := range OptionNames {
		s.say("  %-15s %s", name, OptionHelp[name])
	}
	s.say("  %-15s how many backups to keep", "keep")
	s.say("  %-15s how often a backup is kept: sync, hour, day or week (now: %s)", "backup-every", EveryLabel(s.Opt.Every))
	s.say("  %-15s how often to back up by itself: close, day or week (now: %s)", "backup-pace", PaceText(s.Opt.Pace))
	s.say("Change with:  set addon-settings off   |   set sound on   |   set keep 14")
	s.say("Only some addons:  set addons-only Bartender4,Details,DBM   (or: set addons-only all)")
	s.say("These apply to every PC (stored with the backups in %s).", s.StorageLabel())
	return nil
}

// Set changes one shared option, e.g. Set("graphics", "on") or Set("keep", "14").
func (s *Session) Set(name, value string) error {
	if strings.EqualFold(name, "account") {
		return s.SetAccount(value)
	}
	if strings.EqualFold(name, "main") {
		return s.SetMain(value)
	}
	if strings.EqualFold(name, "addons-only") || strings.EqualFold(name, "only-addons") || strings.EqualFold(name, "which-addons") {
		return s.SetAddons(strings.Split(value, ","))
	}
	switch strings.ToLower(name) {
	case "backup-every", "every", "backups", "frequency":
		return s.SetEvery(value)
	case "backup-pace", "pace", "how-often", "back-up":
		return s.SetPace(value)
	case "keep-local", "local-keep", "keeplocal", "local":
		count, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return errf("Use a number, e.g.  set keep-local 7  (0 keeps none)")
		}
		return s.SetLocalKeep(count)
	case "keep-cloud", "cloud-keep", "cloud":
		name = "keep"
	}
	name, value = strings.ToLower(name), strings.ToLower(value)
	if alias, ok := optionAliases[name]; ok {
		name = alias
	}
	if name == "keep" {
		count, err := strconv.Atoi(value)
		if err != nil {
			return errf("Use a number, e.g.  set keep 14")
		}
		return s.SetKeep(count)
	}
	key, ok := optionKeys[name]
	if !ok || (value != "on" && value != "off") {
		return errf("Use:  set <%s> on|off   or   set keep <number>", strings.Join(OptionNames, " | "))
	}
	flags := s.Opt.Map()
	flags[key] = value == "on"
	if !optionsFromMap(flags, s.Opt).anyOn() {
		return errf("That is the only thing still switched on. Leave at least one kind of file to sync.")
	}
	s.Opt = optionsFromMap(flags, s.Opt)
	if err := s.saveSharedOptions(); err != nil {
		return err
	}
	s.printOptions()
	s.say("This applies to every PC from its next sync.")
	if name == "graphics" && value == "on" {
		s.say("Note: all PCs will now share one set of graphics settings, including resolution.")
	}
	if (name == "graphics" || name == "sound") && value == "on" {
		s.say("Account names, realm lists and hardware choices (monitor, graphics card, speakers) stay as each PC has them.")
	}
	if name == "addon-files" && value == "on" {
		s.say("Note: backups get much larger (often hundreds of MB each).")
	}
	if value == "off" {
		s.say("Note: files of that kind stay as they are on each PC; they are just no longer synced.")
	}
	return nil
}

// CheckAccount tidies and checks the name of a WoW account to sync on its own. "" (or
// "everyone") means the whole settings folder.
func CheckAccount(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.EqualFold(name, "everyone") || strings.EqualFold(name, "all") {
		return "", nil
	}
	if strings.ContainsAny(name, `/\:*?"<>|`) || name == "." || name == ".." || strings.EqualFold(name, "SavedVariables") ||
		len(name) > 64 {
		return "", errf("%q isn't a WoW account name. Use the name of your folder in WTF\\Account, for example 12345678#1.", name)
	}
	return name, nil
}

// SetAccount chooses whose settings this PC syncs: one WoW account's ("" for everyone's).
// It's this PC's own choice; other PCs keep theirs.
func (s *Session) SetAccount(name string) error {
	name, err := CheckAccount(name)
	if err != nil {
		return err
	}
	// If this PC was in step with the backups, it still is: only what it looks at changes.
	st := s.loadState()
	before, err := s.look(s.Opt)
	if err != nil {
		return err
	}
	inStep := before.digest != "" && before.digest == st.LastHash
	s.Cfg.Account = name
	if err := writeJSON(s.ConfigFile(), s.Cfg); err != nil {
		return err
	}
	if inStep {
		after, err := s.look(s.Opt)
		if err != nil {
			return err
		}
		if err := s.saveState(after.digest, st.LastSnapshot); err != nil {
			return err
		}
	}
	if name == "" {
		s.say("This PC now syncs everyone's settings (the whole settings folder).")
		return nil
	}
	s.say("This PC now syncs only the WoW account %s.", name)
	s.say("Other accounts' settings, graphics, sound and the installed addons are shared by everyone on this PC, so they stay as they are.")
	found := false
	for _, a := range AccountsIn(s.WtfDir()) {
		found = found || strings.EqualFold(a, name)
	}
	if !found {
		s.say("There are no settings of %s on this PC yet; they arrive with the next sync, or when you first log in.", name)
	}
	return nil
}

// SetMain chooses the main PC, the one every other PC takes its settings from: "this", the
// name of a PC that has made a backup, or "none". It applies to every PC.
func (s *Session) SetMain(name string) error {
	name = strings.TrimSpace(name)
	switch strings.ToLower(name) {
	case "", "none", "off", "no":
		name = ""
	case "this", "me", "here":
		name = s.Cfg.PCName
	}
	if name != "" {
		found := ""
		for _, pc := range s.KnownPCs() {
			if samePC(pc, name) {
				found = pc
			}
		}
		if found == "" {
			return errf("No PC called %q has made a backup. Use one of: %s (or this, or none).", name,
				strings.Join(s.KnownPCs(), ", "))
		}
		name = found
	}
	before := s.Opt.Main
	s.Opt.Main = name
	if err := s.saveSharedOptions(); err != nil {
		s.Opt.Main = before
		return err
	}
	switch {
	case name == "":
		s.say("There is no main PC now. Changes made on any PC reach the others again.")
	case s.IsMain():
		s.say("This PC (%s) is now the main PC. Your other PCs take their settings from it from their next sync; "+
			"changes made on them stay on that PC and aren't shared.", name)
		if s.latestSnapshot() == "" {
			s.say("It has no backup yet: sync on this PC to make the first one.")
		}
	default:
		s.say("%s is now the main PC. This PC and your other PCs take their settings from it from their next sync; "+
			"changes made on them stay on that PC and aren't shared.", name)
		if s.latestSnapshot() == "" {
			s.say("%s has no backup yet: sync on it first.", name)
		}
	}
	return nil
}

// SetLocalKeep sets how many of its own backups this PC also keeps on itself. It's this PC's
// own choice; 0 keeps none, and removes the copies already kept.
func (s *Session) SetLocalKeep(count int) error {
	if count < 0 || count > 999 {
		return errf("Keep between 0 and 999 copies on this PC.")
	}
	s.Cfg.LocalKeep = count
	if err := writeJSON(s.ConfigFile(), s.Cfg); err != nil {
		return err
	}
	copies := s.LocalCopyList()
	removed := 0
	for len(copies)-removed > count {
		os.Remove(copies[removed])
		removed++
	}
	if count == 0 {
		s.say("No copies of the backups are kept on this PC now; they are only in %s.", s.StorageLabel())
	} else {
		s.say("Keeping the newest %d of this PC's backups on this PC too, in %s", count, s.LocalCopies())
		s.say("They start with this PC's next backup. The number kept in the cloud is separate (set keep).")
	}
	if removed > 0 {
		s.say("Removed %d older copies from this PC.", removed)
	}
	return nil
}

// SetKeep sets how many backups are kept.
func (s *Session) SetKeep(count int) error {
	if count < 1 {
		return errf("Keep at least 1 backup.")
	}
	s.Opt.Keep = count
	if err := s.saveSharedOptions(); err != nil {
		return err
	}
	if !s.usesWebDAV() { // on a NAS, the upload step removes the extra ones
		thinOut(s.SnapshotDir(), s.Opt.Every)
		prune(s.SnapshotDir(), count, s.latestSnapshot())
	}
	s.say("Keeping the newest %d backups in %s (for every PC).", count, s.StorageLabel())
	return nil
}

func (s *Session) launch(exe string) error {
	cmd := exec.Command(exe)
	if s.Mac {
		cmd = exec.Command("open", exe)
	}
	cmd.Dir = s.Cfg.WowDir
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

// Play syncs, starts the game, waits for it to close and syncs again.
// With waitOnly it only does the last two (the game is already running).
func (s *Session) Play(prefer string, waitOnly, noLaunch bool) error {
	wow := s.Cfg.WowDir
	s.clearCancel()
	if waitOnly {
		if !s.GameRunning(wow) {
			s.say("WoW isn't running, so syncing now.")
			return s.Sync(prefer)
		}
		if err := s.Close(); err != nil {
			return err
		}
		s.say("WoW is running. Your settings will be backed up when you quit.")
	} else {
		if err := s.Sync(prefer); err != nil {
			return err
		}
		if err := s.Close(); err != nil {
			return err
		}
		launched := false
		if exes := s.GameExecutables(wow); len(exes) > 0 && !noLaunch {
			if err := s.launch(exes[0]); err != nil {
				s.say("Couldn't start the game automatically (%v).", err)
			} else {
				launched = true
				s.say("Starting %s...", filepath.Base(exes[0]))
			}
		}
		if !launched {
			s.say("Start WoW Forever now (from Battle.net as usual).")
		}
		s.say("Waiting for the game to start. Your settings are backed up when you quit.")
		deadline := time.Now().Add(15 * time.Minute)
		for {
			if name, err := s.FindGameProcess(wow); err == nil && name != "" {
				break
			}
			if time.Now().After(deadline) {
				return errf("The game didn't start within 15 minutes; nothing more to do.")
			}
			if s.sleepOrCancel(s.PollEvery) {
				return errf("Stopped waiting for the game.")
			}
		}
		s.say("Game is running. Have fun!")
	}
	for s.GameRunning(wow) { // "can't tell" counts as running, so this never syncs on a guess
		if s.sleepOrCancel(s.PollEvery) {
			return errf("Stopped waiting. Your settings will be backed up at the next sync.")
		}
	}
	if s.Opt.Pace == "" {
		s.say("Game closed. Backing up...")
	} else {
		s.say("Game closed. Syncing...")
	}
	if s.usesWebDAV() {
		if err := s.remotePull(false); err != nil {
			return err
		}
		s.Opt, _ = loadOptions(s.optionsFile())
	}
	s.Auto = true // the player didn't ask for this backup: make it only when one is due
	return s.Sync(prefer)
}

// ---------------------------------------------------------------- setup

// InstallAddon copies the in-game addon into the addons folder.
func (a *App) InstallAddon(addonsDir string) error {
	if a.AddonFS == nil {
		return nil
	}
	dest := filepath.Join(addonsDir, AddonName)
	err := fs.WalkDir(a.AddonFS, AddonName, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(addonsDir, filepath.FromSlash(path))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := fs.ReadFile(a.AddonFS, path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		return errf("Couldn't install the in-game addon into %s (%v). Syncing still works without it.", dest, err)
	}
	a.say("Installed the in-game addon -> %s", dest)
	return nil
}

func absolute(text string) string {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			text = filepath.Join(home, strings.TrimLeft(text[1:], `/\`))
		}
	}
	if abs, err := filepath.Abs(text); err == nil {
		return abs
	}
	return text
}

func (a *App) samePath(x, y string) bool {
	if a.Windows {
		return strings.EqualFold(filepath.Clean(x), filepath.Clean(y))
	}
	return filepath.Clean(x) == filepath.Clean(y)
}

// customFolder checks a folder the player picked in place of the standard one; it returns ""
// for the standard one. Restoring replaces what is in these folders, so a folder that isn't
// clearly the game's own is refused.
func (a *App) customFolder(value, standard, mustBeNamed, what string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", nil
	}
	chosen := absolute(value)
	if a.samePath(chosen, standard) {
		return "", nil
	}
	if !strings.EqualFold(filepath.Base(chosen), mustBeNamed) {
		return "", errf("The %s folder must be the one named %s. You chose: %s", what, mustBeNamed, chosen)
	}
	if !isDir(chosen) {
		return "", errf("The %s folder doesn't exist: %s", what, chosen)
	}
	return chosen, nil
}

// Setup is what the player fills in on the Settings page.
type Setup struct {
	Wow, Cloud, PCName string
	Storage            string // "folder" or "webdav"
	WebDAV             *WebDAV
	WtfDir, AddonsDir  string          // empty for the standard folders
	Account            string          // sync only this WoW account; empty for the whole settings folder
	Keep               int             // 0 leaves it as it is
	LocalKeep          *int            // copies of its own backups this PC keeps on itself; nil leaves it as it is
	Extra              *Place          // a second place to also back up to; nil leaves it as it is, Storage "none" removes it
	Switches           map[string]bool // by stored name (include_...); missing ones are left as they are
	NoAddon            bool
}

// SaveSetup validates and stores this PC's setup. It reports whether this is the first PC
// to use the backup location.
func (a *App) SaveSetup(in Setup) (*Session, bool, error) {
	if strings.TrimSpace(in.Wow) == "" || !isDir(absolute(in.Wow)) {
		return nil, false, errf("The game folder doesn't exist: %s", in.Wow)
	}
	wow := absolute(in.Wow)
	if !LooksLikeGameFolder(wow) {
		return nil, false, errf("That doesn't look like a WoW game folder: %s\nChoose the folder that holds the "+
			"game program and its WTF and Interface folders, for example ...\\World of Warcraft\\_forever_", wow)
	}
	name := in.PCName
	if strings.TrimSpace(name) == "" {
		name, _ = os.Hostname()
	}
	storage := in.Storage
	if storage != "webdav" {
		storage = "folder"
	}
	account, err := CheckAccount(in.Account)
	if err != nil {
		return nil, false, err
	}
	s := &Session{App: a, Cfg: Config{WowDir: wow, PCName: SafeName(name), Storage: storage, Account: account}}
	if s.Cfg.WtfDir, err = a.customFolder(in.WtfDir, filepath.Join(wow, "WTF"), "WTF", "settings"); err != nil {
		return nil, false, err
	}
	if s.Cfg.AddonsDir, err = a.customFolder(in.AddonsDir, filepath.Join(wow, "Interface", "AddOns"), "AddOns", "addons"); err != nil {
		return nil, false, err
	}
	if storage == "webdav" {
		if in.WebDAV == nil {
			return nil, false, errf("The NAS address is missing.")
		}
		dav := *in.WebDAV
		dav.URL = strings.TrimRight(strings.TrimSpace(dav.URL), "/")
		s.Cfg.WebDAV = &dav
		s.Cfg.CloudDir = a.webdavCache()
		if err := s.remotePull(false); err != nil { // proves the address, user name and password work
			return nil, false, err
		}
	} else {
		if strings.TrimSpace(in.Cloud) == "" || !isDir(absolute(in.Cloud)) {
			return nil, false, errf("The backup folder doesn't exist: %s", in.Cloud)
		}
		s.Cfg.CloudDir = absolute(in.Cloud)
		if err := os.MkdirAll(s.SnapshotDir(), 0o755); err != nil {
			return nil, false, errf("Couldn't create a folder for the backups in %s (%v).", s.Cfg.CloudDir, err)
		}
	}
	opt, existed := loadOptions(s.optionsFile())
	if in.Keep >= 1 {
		opt.Keep = in.Keep
	}
	opt = optionsFromMap(in.Switches, opt)
	if in.LocalKeep != nil {
		if *in.LocalKeep < 0 || *in.LocalKeep > 999 {
			return nil, false, errf("Keep between 0 and 999 copies on this PC.")
		}
		s.Cfg.LocalKeep = *in.LocalKeep
	} else if old := a.LoadConfig(); old != nil {
		s.Cfg.LocalKeep = old.LocalKeep
	}
	if in.Extra != nil {
		if s.Cfg.Extra, err = a.checkExtra(in.Extra, s); err != nil {
			return nil, false, err
		}
	} else if old := a.LoadConfig(); old != nil {
		s.Cfg.Extra = old.Extra
	}
	if old := a.LoadConfig(); old != nil && samePC(opt.Main, old.PCName) && !samePC(old.PCName, s.Cfg.PCName) {
		opt.Main = s.Cfg.PCName // the main PC was renamed; it stays the main PC
	}
	if !opt.anyOn() {
		return nil, false, errf("Leave at least one kind of file to sync switched on.")
	}
	s.Opt = opt
	if err := s.saveSharedOptions(); err != nil {
		return nil, false, err
	}
	if err := s.Close(); err != nil {
		return nil, false, err
	}
	// Choosing whose settings to sync changes only what this PC looks at: if it was in step with
	// the backups, it still is.
	var inStep bool
	var lastSnapshot string
	if old := a.LoadConfig(); old != nil && old.Account != s.Cfg.Account {
		prev := &Session{App: a, Cfg: *old, Opt: s.Opt}
		st := prev.loadState()
		if p, err := prev.look(s.Opt); err == nil && p.digest != "" && p.digest == st.LastHash {
			inStep, lastSnapshot = true, st.LastSnapshot
		}
	}
	if err := writeJSON(a.ConfigFile(), s.Cfg); err != nil { // written owner-only: it may hold the NAS password
		return nil, false, err
	}
	if inStep {
		if p, err := s.look(s.Opt); err == nil {
			s.saveState(p.digest, lastSnapshot)
		}
	}
	if !in.NoAddon {
		if err := a.InstallAddon(s.AddonsDir()); err != nil {
			a.say("%v", err)
		}
	}
	return s, !existed, nil
}

// SnapshotCount is how many backups there are.
func (s *Session) SnapshotCount() int { return s.snapshotCount() }

// Args are the extras a command can take.
type Args struct {
	Prefer   string // "cloud" or "local": which side wins if both changed
	Pick     bool   // restore: choose a backup instead of taking the newest
	NoLaunch bool   // play: don't start the game
	Option   string // set
	Value    string // set
	Count    int    // keep
	Only     string // restore: only these parts, e.g. "addon-settings,sound"
	Addons   string // restore: only these addons, e.g. "DBM,ElvUI"
	DryRun   bool   // restore: only say what would change
	Auto     bool   // sync: not asked for by the player, so it backs up only when one is due
}

// Commands are the names Run understands.
var Commands = []string{"sync", "play", "watch", "backup", "restore", "undo", "list", "status", "options", "set", "keep"}

// Run carries out one command with the storage opened before and uploaded after.
func (a *App) Run(command string, args Args) error {
	known := false
	for _, name := range Commands {
		known = known || name == command
	}
	if !known {
		return errf("Unknown command: %s", command)
	}
	s, err := a.OpenSession(command == "list" || (command == "restore" && args.Pick))
	if err != nil {
		return err
	}
	switch command {
	case "sync":
		s.Auto = args.Auto
		err = s.Sync(args.Prefer)
	case "play":
		err = s.Play(args.Prefer, false, args.NoLaunch)
	case "watch":
		err = s.Play(args.Prefer, true, true)
	case "backup":
		err = s.Backup()
	case "restore":
		if args.Only != "" {
			s.Only = strings.Split(args.Only, ",")
		}
		if args.Addons != "" {
			s.OnlyAddons = strings.Split(args.Addons, ",")
		}
		s.DryRun = args.DryRun
		err = s.Restore(args.Pick)
	case "undo":
		err = s.Undo()
	case "list":
		err = s.List()
	case "status":
		err = s.PrintStatus()
	case "options":
		err = s.PrintOptions()
	case "set":
		err = s.Set(args.Option, args.Value)
	case "keep":
		err = s.SetKeep(args.Count)
	}
	if closeErr := s.Close(); err == nil {
		err = closeErr
	}
	return err
}
