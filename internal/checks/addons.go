package checks

import (
	"strings"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== only some addons

const detailsSV = saved + "/Details.lua"

func onlyChosenAddonsAreSynced(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	for _, p := range []*pc{a, b} {
		p.write(addonSV, "BartenderDB = { on = '"+p.name+"' }\n")
		p.write(detailsSV, "DetailsDB = { on = '"+p.name+"' }\n")
	}
	syncBoth(e, a, b)
	a.set("addons-only", "Bartender")
	a.ok("sync")
	b.ok("sync")
	// From now on, other addons changing on B is B's own business.
	b.write(detailsSV, "DetailsDB = { mine = 'B' }\n")
	b.write(enabled, "B's own enabled addons\n")
	e.out.Reset()
	b.ok("sync")
	check(t, strings.Contains(e.out.String(), "Already up to date"), "B backed up changes to addons that aren't synced: %s", e.out.String())
	a.write(addonSV, "BartenderDB = { changed = 'A' }\n")
	a.write(detailsSV, "DetailsDB = { changed = 'A' }\n")
	a.ok("sync")
	names := newestNames(e)
	check(t, names[addonSV] != "", "the chosen addon's settings weren't backed up")
	_, hasDetails := names[detailsSV]
	_, hasEnabled := names[enabled]
	check(t, !hasDetails, "an addon that wasn't chosen was backed up")
	check(t, !hasEnabled, "the list of enabled addons was backed up although only some addons are chosen")
	check(t, names[binds] != "", "WoW settings stopped being synced")
	b.ok("sync") // no question: B's own changes are to addons that aren't synced
	check(t, b.read(addonSV) == "BartenderDB = { changed = 'A' }\n", "the chosen addon's settings didn't arrive")
	check(t, b.read(detailsSV) == "DetailsDB = { mine = 'B' }\n", "an addon that wasn't chosen was changed")
	check(t, b.read(enabled) == "B's own enabled addons\n", "the list of enabled addons was changed")
}

func addonsLeftOutOfABackupAreNeverRemoved(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	a.write(addonSV, "BartenderDB = {}\n")
	a.write(detailsSV, "DetailsDB = { a = true }\n")
	a.set("addons-only", "Bartender")
	a.ok("sync")
	onlyBartender := e.snapshots()[len(e.snapshots())-1]
	a.set("addons-only", "all")
	b.write(detailsSV, "DetailsDB = { b = true }\n")
	e.pick = func(string, []core.Choice) string { return onlyBartender }
	b.ok("restore", core.Args{Pick: true})
	e.pick = nil
	check(t, b.read(addonSV) == "BartenderDB = {}\n", "the backup's addon wasn't restored")
	check(t, b.read(detailsSV) == "DetailsDB = { b = true }\n", "an addon the backup was made without was removed or changed")
}

func modulesComeWithTheirAddon(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.set("addon-files", "on")
	a.write("Interface/AddOns/ElvUI/ElvUI.toc", "## Title: ElvUI\n")
	a.write("Interface/AddOns/ElvUI_Options/ElvUI_Options.toc", "## Title: ElvUI Options\n")
	a.write("Interface/AddOns/ElvUIExtra/ElvUIExtra.toc", "## Title: not a module\n")
	a.write("Interface/AddOns/DBM-Core/DBM-Core.toc", "## Title: DBM\n")
	a.write("Interface/AddOns/DBM-Party/DBM-Party.toc", "## Title: DBM Party\n")
	a.set("addons-only", "ElvUI,DBM")
	a.ok("sync")
	names := newestNames(e)
	for _, want := range []string{"AddOns/ElvUI/ElvUI.toc", "AddOns/ElvUI_Options/ElvUI_Options.toc", "AddOns/DBM-Core/DBM-Core.toc", "AddOns/DBM-Party/DBM-Party.toc"} {
		_, ok := names[want]
		check(t, ok, "%s wasn't backed up with its addon", want)
	}
	for name := range names {
		if strings.HasPrefix(name, "AddOns/") && !strings.HasPrefix(name, "AddOns/ElvUI/") && !strings.HasPrefix(name, "AddOns/ElvUI_Options/") &&
			!strings.HasPrefix(name, "AddOns/DBM-") {
			t.Fatalf("%s was backed up although it isn't a chosen addon", name)
		}
	}
	families := map[string][]string{}
	for _, f := range core.AddonFamilies(a.session().AddonNames()) {
		families[f.Name] = f.Members
	}
	dbm := strings.Join(families["DBM"], " ")
	check(t, len(families["ElvUI"]) == 2 && strings.Contains(dbm, "DBM-Core") && strings.Contains(dbm, "DBM-Party") && len(families["ElvUIExtra"]) == 1,
		"addons weren't grouped with their modules: %v", families)
}

func choosingAddonsKeepsPCsInStep(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	for _, p := range []*pc{a, b} {
		p.write(detailsSV, "DetailsDB = { on = '"+p.name+"' }\n")
	}
	syncBoth(e, a, b)
	a.set("addons-only", "Bartender")
	a.write(addonSV, "BartenderDB = { new = true }\n")
	e.out.Reset()
	a.ok("sync")
	b.ok("sync") // must not ask which side to keep
	check(t, b.read(addonSV) == "BartenderDB = { new = true }\n", "B didn't get the chosen addon's new settings")
	e.out.Reset()
	b.ok("sync")
	check(t, strings.Contains(e.out.String(), "Already up to date"), "B wasn't settled after the change: %s", e.out.String())
	check(t, b.session().Opt.Addons[0] == "Bartender", "the choice didn't reach B")
	err := a.refused("set", core.Args{Option: "addons-only", Value: "../Bartender"})
	check(t, isSyncError(err), "unclear refusal: %v", err)
}
