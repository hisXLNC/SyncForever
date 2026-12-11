package core

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// WTF/Config.wtf holds graphics and sound settings side by side, along with things that belong
// to one PC only (account name, realm list, which monitor and speakers to use). So it is never
// copied as a whole file: its lines are synced one by one, by kind.

// ConfigArc is the name Config.wtf has inside a backup made by an older version.
const ConfigArc = "WTF/Config.wtf"

var configLine = regexp.MustCompile(`^\s*(?i:SET)\s+(\S+)\s+"(.*)"\s*$`)

// Lines with these names are never synced.
var neverSynced = map[string]bool{
	"accountname": true, "accountlist": true, "portal": true, "realmlist": true, "realmlistbn": true,
	"realmname": true, "lastcharacterindex": true, "installtype": true, "gametype": true,
	"agentuilocale": true, "hwdetect": true, "lastaddonversion": true, "launchergamecode": true,
}

// ConfigKind says whether a Config.wtf setting is about "graphics" or "sound", or "" for
// settings that stay with each PC.
func ConfigKind(name string) string {
	lower := strings.ToLower(name)
	if neverSynced[lower] || strings.Contains(lower, "telemetry") {
		return ""
	}
	for _, word := range []string{"adapter", "driver", "device", "monitor"} {
		if strings.Contains(lower, word) {
			return "" // hardware this PC happens to have
		}
	}
	if strings.HasPrefix(lower, "sound_") || strings.HasPrefix(lower, "voice") || strings.Contains(lower, "volume") {
		return "sound"
	}
	return "graphics"
}

// configKinds lists the kinds of Config.wtf setting a set of options covers.
func configKinds(opt Options) map[string]bool {
	return map[string]bool{"graphics": opt.Graphics, "sound": opt.Sound}
}

// parseConfig returns the settings of the wanted kinds from the text of a Config.wtf file.
func parseConfig(data []byte, kinds map[string]bool) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		m := configLine.FindStringSubmatch(strings.TrimRight(line, "\r"))
		if m != nil && kinds[ConfigKind(m[1])] {
			values[m[1]] = m[2]
		}
	}
	return values
}

func (s *Session) configFile() string { return filepath.Join(s.WtfDir(), "Config.wtf") }

// configValues returns this PC's settings of the kinds switched on in opt.
func (s *Session) configValues(opt Options) (map[string]string, error) {
	kinds := configKinds(s.eff(opt))
	if !kinds["graphics"] && !kinds["sound"] {
		return map[string]string{}, nil
	}
	data, err := os.ReadFile(s.configFile())
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parseConfig(data, kinds), nil
}

// configDifferences counts the settings of one kind that differ between a backup and this PC.
func configDifferences(theirs, ours map[string]string, kind string) int {
	lower := func(m map[string]string) map[string]string {
		l := map[string]string{}
		for name, value := range m {
			l[strings.ToLower(name)] = value
		}
		return l
	}
	t, o := lower(theirs), lower(ours)
	n := 0
	for name, value := range t {
		if ConfigKind(name) == kind {
			if own, ok := o[name]; !ok || own != value {
				n++
			}
		}
	}
	for name := range o {
		if _, ok := t[name]; !ok && ConfigKind(name) == kind {
			n++
		}
	}
	return n
}

// backupConfig returns the Config.wtf settings stored in a backup and the kinds it was made with.
// Older versions stored the whole file, so for their backups the file itself is read.
func backupConfig(m *Manifest, entries []*zip.File) (map[string]string, map[string]bool, error) {
	_, hasGraphics := m.Opts["include_graphics"]
	_, hasSound := m.Opts["include_sound"]
	if hasGraphics || hasSound {
		return m.Config, map[string]bool{"graphics": m.Opts["include_graphics"], "sound": m.Opts["include_sound"]}, nil
	}
	if !m.Opts[legacyConfigKey] {
		return nil, map[string]bool{}, nil
	}
	for _, f := range entries {
		if strings.EqualFold(f.Name, ConfigArc) {
			rc, err := f.Open()
			if err != nil {
				return nil, nil, err
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				return nil, nil, err
			}
			kinds := map[string]bool{"graphics": true, "sound": true}
			return parseConfig(data, kinds), kinds, nil
		}
	}
	return nil, map[string]bool{}, nil // the file wasn't there; leave this PC's alone
}

// mergeConfig puts the backup's settings of the given kinds into this PC's Config.wtf: lines of
// those kinds are replaced, removed when the backup doesn't have them, or added. Every other line
// stays exactly as it was. It returns how many settings changed.
func (s *Session) mergeConfig(values map[string]string, kinds map[string]bool) (int, error) {
	path := s.configFile()
	old, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return 0, err
	}
	newline := "\n"
	if bytes.Contains(old, []byte("\r\n")) {
		newline = "\r\n"
	}
	byName := map[string]string{}
	for name := range values {
		byName[strings.ToLower(name)] = name
	}
	used := map[string]bool{}
	changed := 0
	text := strings.TrimRight(string(old), "\r\n")
	var lines []string
	if text != "" {
		for _, line := range strings.Split(text, "\n") {
			line = strings.TrimRight(line, "\r")
			m := configLine.FindStringSubmatch(line)
			if m == nil || !kinds[ConfigKind(m[1])] {
				lines = append(lines, line)
				continue
			}
			lower := strings.ToLower(m[1])
			name, ok := byName[lower]
			if !ok || used[lower] {
				changed++ // not in the backup (or listed twice here): drop it
				continue
			}
			used[lower] = true
			if values[name] != m[2] {
				changed++
				line = "SET " + m[1] + ` "` + values[name] + `"`
			}
			lines = append(lines, line)
		}
	}
	var added []string
	for lower, name := range byName {
		if !used[lower] && kinds[ConfigKind(name)] {
			added = append(added, "SET "+name+` "`+values[name]+`"`)
		}
	}
	sort.Strings(added)
	lines = append(lines, added...)
	changed += len(added)
	if changed == 0 {
		return 0, nil
	}
	if isReadOnly(path) {
		return 0, &os.PathError{Op: "replace", Path: path, Err: os.ErrPermission}
	}
	body := []byte(strings.Join(lines, newline) + newline)
	tmp := path + ".syncforever-tmp"
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return 0, err
	}
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return 0, err
	}
	if back, err := os.ReadFile(path); err != nil || !bytes.Equal(back, body) {
		return 0, errf("Config.wtf did not arrive intact. Your previous settings were saved before the restore; " +
			"use Undo in 'Restore a backup...' (or the undo command) to put them back.")
	}
	return changed, nil
}
