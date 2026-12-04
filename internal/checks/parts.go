package checks

import (
	"strings"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== restoring only some parts

func restoreOnlySomeParts(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.set("sound", "on")
	a.write(saved+"/Bartender.lua", "BartenderDB = { newer = true }\n")
	a.write(binds, "binds A2\n")
	a.write("WTF/Config.wtf", strings.Replace(configText("A"), `Sound_MasterVolume "A"`, `Sound_MasterVolume "A2"`, 1))
	a.ok("sync")
	newest := e.snapshots()[len(e.snapshots())-1]
	b.write(binds, "binds B2\n")
	b.ok("restore", core.Args{Only: "addon-settings,sound"})
	check(t, b.read(saved+"/Bartender.lua") == "BartenderDB = { newer = true }\n", "addon settings weren't restored")
	check(t, b.cvar("Sound_MasterVolume") == "A2", "sound wasn't restored")
	check(t, b.read(binds) == "binds B2\n", "WoW settings were restored although not chosen")
	check(t, b.cvar("gxWindowedResolution") == "B", "graphics changed although switched off")
	snaps := e.snapshots()
	check(t, snaps[len(snaps)-1] != newest && strings.HasSuffix(snaps[len(snaps)-1], "_B.zip"),
		"the mix wasn't saved as the newest backup")
	check(t, zipNames(t, snaps[len(snaps)-1])[binds] == "binds B2\n", "the newest backup doesn't hold the mix")
	e.out.Reset()
	b.ok("sync")
	check(t, strings.Contains(e.out.String(), "Already up to date"), "the next sync wasn't quiet: %s", e.out.String())
}

func undoAfterRestoringSomeParts(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.write(saved+"/Bartender.lua", "BartenderDB = { newer = true }\n")
	a.write(binds, "binds A2\n")
	a.ok("sync")
	b.write(saved+"/Bartender.lua", "BartenderDB = { mine = true }\n")
	b.write(binds, "binds B2\n")
	e.answer = "local"
	b.ok("sync") // B's own edits become the newest backup
	e.answer = ""
	older := e.snapshots()[len(e.snapshots())-2] // A's
	e.pick = func(string, []core.Choice) string { return older }
	b.ok("restore", core.Args{Pick: true, Only: "addon-settings"})
	e.pick = nil
	check(t, b.read(saved+"/Bartender.lua") == "BartenderDB = { newer = true }\n", "the chosen part wasn't restored")
	check(t, b.read(binds) == "binds B2\n", "WoW settings changed although not chosen")
	b.ok("undo")
	check(t, b.read(saved+"/Bartender.lua") == "BartenderDB = { mine = true }\n", "undo didn't bring the addon settings back")
	check(t, b.read(binds) == "binds B2\n", "undo changed WoW settings")
}

func partsThatCantBeRestoredAreRefused(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.ok("sync")
	before := tree(b.game)
	for _, only := range []string{"graphics", "addon-files", "nonsense"} {
		err := b.refused("restore", core.Args{Only: only})
		check(t, err != nil, "restoring only %s wasn't refused", only)
	}
	same(t, tree(b.game), before, "a refused restore changed something")
}

func comparingShowsWhatARestoreWouldChange(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.set("sound", "on")
	a.write(saved+"/Bartender.lua", "BartenderDB = { newer = true }\n")
	a.write(saved+"/Details.lua", "DetailsDB = { fresh = true }\n")
	a.write("WTF/Config.wtf", strings.Replace(configText("A"), `Sound_MasterVolume "A"`, `Sound_MasterVolume "A2"`, 1))
	a.ok("sync")
	before := tree(b.game)
	diff, err := b.session().CompareWith(e.snapshots()[len(e.snapshots())-1])
	check(t, err == nil, "comparing failed: %v", err)
	if err != nil {
		return
	}
	addons := diff["addon-settings"]
	check(t, addons != nil && addons.Changed == 2 && strings.Join(addons.Names, ",") == "Bartender,Details",
		"addon settings: %+v", addons)
	check(t, diff["game-settings"] != nil && diff["game-settings"].Changed == 0, "WoW settings: %+v", diff["game-settings"])
	check(t, diff["sound"] != nil && diff["sound"].Changed == 1, "sound: %+v", diff["sound"])
	check(t, diff["graphics"] == nil, "graphics is off but was compared")
	same(t, tree(b.game), before, "comparing changed something")
}
