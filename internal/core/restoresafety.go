package core

import (
	"archive/zip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ---------------------------------------------------------------- keeping restores safe

// PreRestorePrefix starts the name of the full copy of the WTF folder made before every restore,
// next to the WTF folder: _forever_/SyncForever_PreRestore_2026-12-11_0032.
const PreRestorePrefix = "SyncForever_PreRestore_"

// PreRestoreKept is how many of those full copies are kept.
const PreRestoreKept = 5

var preRestoreName = regexp.MustCompile(`^SyncForever_PreRestore_(\d{4}-\d{2}-\d{2}_\d{4})(?:_(\d{2})(?:-(\d{1,3}))?)?$`)

// copyOrder is where a copy's name puts it in time: the minute, the second (-1 when the name
// has none) and which copy in that second.
type copyOrder struct {
	minute    string
	second, n int
}

func orderOf(name string) copyOrder {
	m := preRestoreName.FindStringSubmatch(filepath.Base(name))
	if m == nil {
		return copyOrder{}
	}
	o := copyOrder{minute: m[1], second: -1, n: 1}
	if m[2] != "" {
		fmt.Sscan(m[2], &o.second)
	}
	if m[3] != "" {
		fmt.Sscan(m[3], &o.n)
	}
	return o
}

func (a copyOrder) before(b copyOrder) bool {
	if a.minute != b.minute {
		return a.minute < b.minute
	}
	if a.second != b.second {
		return a.second < b.second
	}
	return a.n < b.n
}

// PreRestoreCopies lists the full copies of the WTF folder made before restores, oldest first.
func (s *Session) PreRestoreCopies() []string {
	parent := filepath.Dir(s.WtfDir())
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil
	}
	var out []string
	for _, entry := range entries {
		if entry.IsDir() && entry.Type()&fs.ModeSymlink == 0 && preRestoreName.MatchString(entry.Name()) {
			out = append(out, filepath.Join(parent, entry.Name()))
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return orderOf(out[i]).before(orderOf(out[j])) })
	return out
}

// copyWholeWTF copies everything in the WTF folder, whatever is chosen to sync, to a new folder
// next to it, checks the copy, and keeps the newest few such copies. It returns where it went.
func (s *Session) copyWholeWTF() (string, error) {
	wtf := s.WtfDir()
	if !isDir(wtf) {
		return "", nil
	}
	// The name is the minute, so it reads easily; when that would not come after every earlier
	// copy (more than one restore in a minute), the second is added, and then a count.
	now := time.Now()
	var last copyOrder
	if earlier := s.PreRestoreCopies(); len(earlier) > 0 {
		last = orderOf(earlier[len(earlier)-1])
	}
	minute, second := PreRestorePrefix+now.Format("2006-01-02_1504"), now.Format("05")
	taken := func(name string) bool {
		_, err := os.Lstat(filepath.Join(filepath.Dir(wtf), name))
		return err == nil || !last.before(orderOf(name)) && last.minute == orderOf(name).minute
	}
	name := minute
	for n := 1; taken(name); n++ { // a clock set back can't stop a restore: the name is only made unique
		if n > 999 {
			return "", fmt.Errorf("too many restores at once")
		}
		name = minute + "_" + second
		if n > 1 {
			name = fmt.Sprintf("%s_%s-%d", minute, second, n)
		}
	}
	dest := filepath.Join(filepath.Dir(wtf), name)
	partial := dest + ".partial"
	os.RemoveAll(partial)
	files, bytes := 0, int64(0)
	err := filepath.WalkDir(wtf, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(wtf, path)
		if err != nil {
			return err
		}
		target := filepath.Join(partial, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if !d.Type().IsRegular() || strings.HasSuffix(path, ".syncforever-tmp") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if err := copyFile(path, target); err != nil {
			return err
		}
		copied, err := os.Stat(target)
		if err != nil || copied.Size() != info.Size() {
			return fmt.Errorf("the copy of %s didn't come out whole", rel)
		}
		os.Chtimes(target, info.ModTime(), info.ModTime())
		files++
		bytes += info.Size()
		return nil
	})
	if err == nil {
		err = os.Rename(partial, dest)
	}
	if err != nil {
		os.RemoveAll(partial)
		return "", err
	}
	copies := s.PreRestoreCopies()
	for len(copies) > PreRestoreKept {
		os.RemoveAll(copies[0])
		copies = copies[1:]
	}
	s.say("Saved a full copy of your WTF folder first (%d files, %s) -> %s", files, HumanSize(bytes), dest)
	return dest, nil
}

// restorePlan is what a restore would do to this PC's files.
type restorePlan struct {
	added, replaced, same, removed []string
	newer                          []string         // files here changed after the backup was made, that the restore replaces or removes
	newerWhen                      map[string]int64 // when each of those was last changed
	cachesLeft, oldLeft            int              // files in the backup left alone: game caches, and the game's .bak and .old copies
	addonList                      []string         // addons a restore turns on or off, in words
}

// planRestore works out what restoring the chosen files would change, and which of the files it
// replaces or removes were changed here after the backup was made.
func (s *Session) planRestore(m *Manifest, chosen []string, crcs map[string]uint32, current map[string]string,
	removals []string) restorePlan {
	plan := restorePlan{newerWhen: map[string]int64{}}
	madeAt := time.Unix(m.Time, 0).Add(2 * time.Second) // a little leeway for file times
	noteNewer := func(arc string) {
		if info, err := os.Stat(current[arc]); err == nil && info.ModTime().After(madeAt) {
			plan.newer = append(plan.newer, arc)
			plan.newerWhen[arc] = info.ModTime().Unix()
		}
	}
	for _, arc := range chosen {
		local, ok := current[arc]
		if !ok {
			plan.added = append(plan.added, arc)
			continue
		}
		if crc, err := fileCRC(local); err == nil && crc == crcs[arc] {
			plan.same = append(plan.same, arc)
			continue
		}
		plan.replaced = append(plan.replaced, arc)
		noteNewer(arc)
	}
	for _, arc := range removals {
		plan.removed = append(plan.removed, arc)
		noteNewer(arc)
	}
	sort.Strings(plan.newer)
	return plan
}

// newerQuestion asks before replacing files changed here after the backup was made.
func (s *Session) newerQuestion(m *Manifest, plan restorePlan) error {
	var lines []string
	for i, arc := range plan.newer {
		if i == 10 {
			lines = append(lines, fmt.Sprintf("  ...and %d more", len(plan.newer)-10))
			break
		}
		lines = append(lines, fmt.Sprintf("  %s (changed %s)", strings.TrimPrefix(arc, "WTF/"), ShortWhen(plan.newerWhen[arc], time.Now())))
	}
	answer, err := s.Ask(fmt.Sprintf("%d file(s) on this PC were changed after this backup was made (%s), so restoring it "+
		"would replace newer settings:\n%s\nA full copy of your WTF folder is saved first either way.",
		len(plan.newer), ShortWhen(m.Time, time.Now()), strings.Join(lines, "\n")),
		[]Choice{{"cancel", "Don't restore"}, {"go", "Restore anyway, replacing the newer files"}})
	if err != nil {
		return err
	}
	if answer != "go" {
		return errf("Nothing was restored.")
	}
	return nil
}

// sayPlan prints what a restore would do, for a dry run.
func (s *Session) sayPlan(m *Manifest, plan restorePlan, configChanges map[string]int) {
	s.say("Dry run: nothing was changed. Restoring %s's backup of %s (%s) would:", m.PC, WhenText(m.Time), HumanAge(m.Time))
	list := func(what string, names []string) {
		if len(names) == 0 {
			return
		}
		s.say("  %s %d file(s):", what, len(names))
		for i, name := range names {
			if i == 40 {
				s.say("    ...and %d more", len(names)-40)
				break
			}
			s.say("    %s", name)
		}
	}
	list("replace", plan.replaced)
	list("add", plan.added)
	list("remove", plan.removed)
	if len(plan.replaced)+len(plan.added)+len(plan.removed) == 0 {
		s.say("  change no files: they are the same as on this PC (%d checked).", len(plan.same))
	} else {
		s.say("  leave %d file(s) as they are, because they are already the same.", len(plan.same))
	}
	for _, kind := range []string{"graphics", "sound"} {
		if n, ok := configChanges[kind]; ok {
			s.say("  change %d %s setting(s) in Config.wtf.", n, kind)
		}
	}
	if len(plan.addonList) > 0 {
		s.say("  change which addons are on:")
		for _, line := range plan.addonList {
			s.say("    %s", line)
		}
	}
	if len(plan.newer) > 0 {
		s.say("  Careful: %d of these files were changed on this PC after the backup was made:", len(plan.newer))
		for _, arc := range plan.newer {
			s.say("    %s (changed %s)", arc, ShortWhen(plan.newerWhen[arc], time.Now()))
		}
	}
	if plan.cachesLeft > 0 {
		s.say("  leave alone %d game cache file(s) (keybinds, macros, chat, layout); tick Game caches to include them.", plan.cachesLeft)
	}
	if plan.oldLeft > 0 {
		s.say("  leave alone %d .bak and .old file(s): the game makes those itself.", plan.oldLeft)
	}
}

// ---------------------------------------------------------------- which addons are on

// addonStates reads an AddOns.txt: each addon and whether it is on.
func addonStates(text string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		name, state, ok := strings.Cut(line, ":")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		out[strings.TrimSpace(name)] = strings.HasPrefix(strings.ToLower(strings.TrimSpace(state)), "enabled")
	}
	return out
}

// addonListChanges says, in words, which addons restoring an AddOns.txt turns on or off for one
// character, e.g. "AzerothGPS: on -> off (Thrall on Realm)".
func addonListChanges(arc, mine, theirs string) []string {
	now, then := addonStates(mine), addonStates(theirs)
	parts := strings.Split(arc, "/")
	who := ""
	if len(parts) >= 3 {
		who = fmt.Sprintf(" (%s on %s)", parts[len(parts)-2], parts[len(parts)-3])
	}
	var names []string
	for name := range now {
		names = append(names, name)
	}
	for name := range then {
		if _, ok := now[name]; !ok {
			names = append(names, name)
		}
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	word := map[bool]string{true: "on", false: "off"}
	var out []string
	for _, name := range names {
		was, hadIt := now[name]
		will, hasIt := then[name]
		switch {
		case hadIt && hasIt && was != will:
			out = append(out, fmt.Sprintf("%s: %s -> %s%s", name, word[was], word[will], who))
		case hadIt && !hasIt && was:
			out = append(out, fmt.Sprintf("%s: on -> not listed (the game decides)%s", name, who))
		case !hadIt && hasIt:
			out = append(out, fmt.Sprintf("%s: not listed -> %s%s", name, word[will], who))
		}
	}
	return out
}

// madeWith says which kinds of file a backup was made with, by the names they are stored by.
func madeWith(m *Manifest) map[string]bool {
	made := map[string]bool{"include_addon_settings": true, "include_game_settings": true, "include_addons": false}
	for _, name := range m.Roots {
		if name == "AddOns" {
			made["include_addons"] = true
		}
	}
	for key, value := range m.Opts {
		made[key] = value
	}
	return made
}

// readZipFile reads one small file from a backup.
func readZipFile(f *zip.File) (string, error) {
	rc, err := f.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, 4<<20))
	return string(data), err
}
