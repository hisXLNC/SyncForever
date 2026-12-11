package core

import (
	"archive/zip"
	"path/filepath"
	"sort"
	"strings"
)

// PartDiff says how one part of a backup differs from what is on this PC.
type PartDiff struct {
	Changed int      `json:"changed"` // files (or settings) that are different, missing here, or extra here
	Names   []string `json:"names"`   // the addons concerned, where that makes sense
}

func partOf(key string) string {
	for name, k := range optionKeys {
		if k == key {
			return name
		}
	}
	return ""
}

// addonOf names the addon a file belongs to, or "" if it isn't an addon's.
func addonOf(arc string) string {
	parts := strings.Split(arc, "/")
	if parts[0] == "AddOns" && len(parts) > 2 {
		return parts[1]
	}
	lower := strings.ToLower(arc)
	if strings.Contains(lower, "/savedvariables/") && strings.HasSuffix(lower, ".lua") {
		name := parts[len(parts)-1]
		return name[:len(name)-4]
	}
	return ""
}

// AddonDiff is one addon a restore can bring back, with its modules, and whether restoring it
// would change anything on this PC.
type AddonDiff struct {
	Name    string   `json:"name"`
	Members []string `json:"members"` // the folders and settings files it covers
	Changed bool     `json:"changed"`
}

// Comparison says how a backup differs from this PC: per part (by 'set' name), and per addon.
type Comparison struct {
	Parts  map[string]*PartDiff `json:"parts"`
	Addons []AddonDiff          `json:"addons"` // every addon the backup has, or a restore would remove
}

// CompareWith reports how a backup differs from this PC's settings. It reads only; nothing is
// changed. Parts switched off here or absent from the backup are left out.
func (s *Session) CompareWith(snapshot string) (*Comparison, error) {
	known := false
	for _, candidate := range append(append(s.ListSnapshots(), s.LocalBackupList()...), s.LocalCopyList()...) {
		known = known || candidate == snapshot
	}
	if !known {
		return nil, errf("That backup isn't there any more.")
	}
	manifest, err := ReadManifest(snapshot)
	if err != nil {
		return nil, err
	}
	base := filepath.Base(snapshot)
	zr, err := zip.OpenReader(snapshot)
	if err != nil {
		return nil, errf("The backup %s is damaged or still downloading. Try again shortly.", base)
	}
	defer zr.Close()
	entries, err := checkArchive(zr, base)
	if err != nil {
		return nil, err
	}
	out := map[string]*PartDiff{}
	names := map[string]map[string]bool{}
	addons := map[string]bool{} // every addon concerned: in the backup, or removed by a restore
	addonPart := func(arc string) bool {
		part := partOf(Category(arc))
		return out[part] != nil && (part == "addon-settings" || part == "addon-files")
	}
	for _, part := range s.partsHere(manifest) {
		out[part] = &PartDiff{Names: []string{}}
		names[part] = map[string]bool{}
	}
	note := func(arc string) {
		part := partOf(Category(arc))
		if out[part] == nil {
			return
		}
		out[part].Changed++
		if addon := addonOf(arc); addon != "" {
			names[part][addon] = true
		}
	}
	current, err := s.collect(s.Opt)
	if err != nil {
		return nil, err
	}
	inBackup := map[string]bool{}
	for _, f := range entries {
		if skipped(f.Name, s.Opt) || !s.inScope(f.Name) {
			continue
		}
		inBackup[f.Name] = true
		if name := addonOf(f.Name); name != "" && addonPart(f.Name) {
			addons[name] = true
		}
		local, ok := current[f.Name]
		if !ok {
			note(f.Name)
			continue
		}
		crc, err := fileCRC(local)
		if err != nil || crc != f.CRC32 {
			note(f.Name)
		}
	}
	for arc := range current {
		if !inBackup[arc] && (manifest.Account == "" || inAccount(arc, manifest.Account)) && !leftOutAddon(arc, manifest.Addons) {
			note(arc) // a restore would remove it
			if name := addonOf(arc); name != "" && addonPart(arc) {
				addons[name] = true
			}
		}
	}
	// Graphics and sound are lines in Config.wtf, compared one by one.
	values, madeWith, err := backupConfig(manifest, entries)
	if err != nil {
		return nil, errf("The backup %s is damaged or still downloading. Try again shortly.", base)
	}
	mine, err := s.configValues(s.Opt)
	if err != nil {
		return nil, err
	}
	lower := func(m map[string]string) map[string]string {
		l := map[string]string{}
		for name, value := range m {
			l[strings.ToLower(name)] = value
		}
		return l
	}
	theirs, ours := lower(values), lower(mine)
	for _, kind := range []string{"graphics", "sound"} {
		if out[kind] == nil || !madeWith[kind] {
			continue
		}
		for name, value := range theirs {
			if ConfigKind(name) == kind {
				if own, ok := ours[name]; !ok || own != value {
					out[kind].Changed++
				}
			}
		}
		for name := range ours {
			if _, ok := theirs[name]; !ok && ConfigKind(name) == kind {
				out[kind].Changed++
			}
		}
	}
	changed := map[string]bool{}
	for part, set := range names {
		for name := range set {
			out[part].Names = append(out[part].Names, name)
			changed[strings.ToLower(name)] = true
		}
		sort.Strings(out[part].Names)
	}
	list := make([]string, 0, len(addons))
	for name := range addons {
		list = append(list, name)
	}
	result := &Comparison{Parts: out, Addons: []AddonDiff{}}
	for _, family := range AddonFamilies(list) {
		diff := AddonDiff{Name: family.Name, Members: family.Members}
		for _, member := range family.Members {
			diff.Changed = diff.Changed || changed[strings.ToLower(member)]
		}
		result.Addons = append(result.Addons, diff)
	}
	return result, nil
}
