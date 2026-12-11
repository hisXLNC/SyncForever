package core

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// ---------------------------------------------------------------- only some addons

// An addon's settings file is named after its folder (Bartender4 -> Bartender4.lua), so one
// name picks both. A name also covers the addon's own modules, the folders named after it
// followed by - _ or . (ElvUI covers ElvUI_Options; DBM covers DBM-Core and DBM-StatusBarTimers).

// addonCovered reports whether the addon called name is among the chosen ones. No choice at
// all means every addon.
func addonCovered(name string, chosen []string) bool {
	if len(chosen) == 0 {
		return true
	}
	lower := strings.ToLower(name)
	for _, c := range chosen {
		c = strings.ToLower(c)
		if lower == c {
			return true
		}
		if strings.HasPrefix(lower, c) && strings.ContainsRune("-_.", rune(lower[len(c)])) {
			return true
		}
	}
	return false
}

// isAddonFile reports whether a file belongs to an addon: its settings, or the addon itself.
func isAddonFile(arc string) bool {
	switch Category(arc) {
	case "include_addon_settings", "include_addons", "include_addon_list":
		return true
	}
	return false
}

// leftOutAddon reports whether a file is an addon's that isn't among the chosen ones. While only
// some addons are chosen, files that belong to no single addon (the per-character list of which
// addons are enabled, loose files in AddOns) are left out too: they concern every addon.
func leftOutAddon(arc string, chosen []string) bool {
	if len(chosen) == 0 || !isAddonFile(arc) {
		return false
	}
	name := addonOf(arc)
	return name == "" || !addonCovered(name, chosen)
}

// CheckAddons tidies a list of addon names to sync on their own. An empty list (or "all")
// means every addon.
func CheckAddons(names []string) ([]string, error) {
	seen := map[string]bool{}
	out := []string{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if strings.EqualFold(name, "all") || strings.EqualFold(name, "everything") {
			return []string{}, nil
		}
		if strings.ContainsAny(name, `/\:*?"<>|,`) || name == "." || name == ".." || len(name) > 100 {
			return nil, errf("%q isn't an addon name. Use the addon's folder name in Interface\\AddOns, for example Bartender4.", name)
		}
		if !seen[strings.ToLower(name)] {
			seen[strings.ToLower(name)] = true
			out = append(out, name)
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i]) < strings.ToLower(out[j]) })
	return out, nil
}

func sameAddons(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

// AddonFamily is one choice in the list of addons: an addon and its modules.
type AddonFamily struct {
	Name    string   `json:"name"`
	Members []string `json:"members"` // the folders and settings files it covers on this PC
}

// AddonFamilies groups addon names: modules go with their addon, and folders that share a
// first word (DBM-Core, DBM-Party) go together under it when there are several.
func AddonFamilies(names []string) []AddonFamily {
	set := map[string]string{}
	for _, n := range names {
		if n != "" {
			set[strings.ToLower(n)] = n
		}
	}
	firstWord := func(n string) string {
		if i := strings.IndexAny(n, "-_."); i > 0 {
			return n[:i]
		}
		return ""
	}
	shared := map[string]int{}
	for lower := range set {
		if w := firstWord(lower); w != "" {
			shared[w]++
		}
	}
	families := map[string]*AddonFamily{}
	for lower, name := range set {
		root := name
		// The shortest other name it is a module of.
		for otherLower, other := range set {
			if otherLower != lower && addonCovered(name, []string{other}) && len(other) < len(root) {
				root = other
			}
		}
		if root == name {
			if w := firstWord(lower); w != "" && shared[w] > 1 {
				if _, exists := set[w]; !exists {
					root = name[:len(w)]
				}
			}
		}
		key := strings.ToLower(root)
		if families[key] == nil {
			families[key] = &AddonFamily{Name: root}
		}
		families[key].Members = append(families[key].Members, name)
	}
	out := make([]AddonFamily, 0, len(families))
	for _, f := range families {
		sort.Slice(f.Members, func(i, j int) bool { return strings.ToLower(f.Members[i]) < strings.ToLower(f.Members[j]) })
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// AddonNames lists the addons on this PC: the ones installed and the ones with saved settings,
// plus any already chosen. SyncForever's own addon is left out; it's never synced.
func (s *Session) AddonNames() []string {
	return uniqueAddons(append(s.addonsHere(), s.Opt.Addons...))
}

func uniqueAddons(names []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, n := range names {
		if !seen[strings.ToLower(n)] && !strings.EqualFold(n, AddonName) {
			seen[strings.ToLower(n)] = true
			out = append(out, n)
		}
	}
	return out
}

// addonsHere lists the addons installed or with saved settings on this PC.
func (s *Session) addonsHere() []string {
	var names []string
	if entries, err := os.ReadDir(s.AddonsDir()); err == nil {
		for _, e := range entries {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
	}
	filepath.WalkDir(filepath.Join(s.WtfDir(), "Account"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if strings.Count(strings.TrimPrefix(path, s.WtfDir()), string(filepath.Separator)) > 6 {
				return filepath.SkipDir
			}
			return nil
		}
		lower := strings.ToLower(d.Name())
		if strings.EqualFold(filepath.Base(filepath.Dir(path)), "SavedVariables") && strings.HasSuffix(lower, ".lua") &&
			!strings.HasPrefix(lower, "blizzard_") {
			names = append(names, d.Name()[:len(d.Name())-4])
		}
		return nil
	})
	return uniqueAddons(names)
}

// SetAddons chooses the addons to sync: names, or none for every addon. It applies to every PC.
func (s *Session) SetAddons(names []string) error {
	list, err := CheckAddons(names)
	if err != nil {
		return err
	}
	if !s.Opt.AddonSettings && !s.Opt.AddonFiles {
		s.say("Note: addon settings and installed addons are both switched off, so no addon is synced until one is on.")
	}
	before := s.Opt.Addons
	s.Opt.Addons = list
	if err := s.saveSharedOptions(); err != nil {
		s.Opt.Addons = before
		return err
	}
	if len(list) == 0 {
		s.say("Every addon is synced again. This applies to every PC from its next sync.")
		return nil
	}
	s.say("Only these addons are synced now: %s. This applies to every PC from its next sync.", strings.Join(list, ", "))
	s.say("Other addons' settings, and which addons are enabled per character, stay as each PC has them.")
	var missing []string
	here := s.addonsHere()
	for _, name := range list {
		found := false
		for _, n := range here {
			found = found || addonCovered(n, []string{name})
		}
		if !found {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		s.say("Not on this PC (yet): %s. Check the spelling if that's unexpected.", strings.Join(missing, ", "))
	}
	return nil
}
