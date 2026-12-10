package checks

import (
	"os"
	"strings"
	"time"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== a PC several people play on

const (
	sister      = "WTF/Account/SISTER"
	sisterSaved = sister + "/SavedVariables/Bartender.lua"
)

// sharedPC sets up a home PC A that syncs everything, and a PC B that several people play on,
// which syncs only MYACCOUNT. B also has a sister's account, and its own graphics, sound and addons.
func sharedPC(e *env) (a, b *pc) {
	a = e.makePC("A", true, true)
	b = e.makePC("B", true, false)
	b.write(sisterSaved, "BartenderDB = { sister = true }\n")
	b.write(sister+"/bindings-cache.wtf", "sister's binds\n")
	b.setup(core.Setup{NoAddon: true, Account: "MYACCOUNT"})
	a.set("graphics", "on")
	a.set("sound", "on")
	a.set("addon-files", "on")
	a.write(binds, "my binds from home\n")
	a.ok("sync")
	return a, b
}

func onlyMyAccountIsBroughtIn(t *T) {
	e := newEnv(t)
	a, b := sharedPC(e)
	outside := b.outsideSettings()
	b.ok("sync", core.Args{Prefer: "cloud"})
	check(t, b.read(binds) == "my binds from home\n", "my settings weren't brought in")
	check(t, b.read(saved+"/Bartender.lua") == a.read(saved+"/Bartender.lua"), "my addon settings weren't brought in")
	check(t, b.read(sisterSaved) == "BartenderDB = { sister = true }\n" && b.read(sister+"/bindings-cache.wtf") == "sister's binds\n",
		"the other account's settings were touched")
	check(t, b.read("WTF/Config.wtf") == configText("B"), "graphics and sound shared by everyone on the PC were changed")
	same(t, b.outsideSettings(), outside, "something outside the settings folder (the shared addons) changed")
	check(t, b.exists(saved+"/SyncForever.lua") && !b.exists(sister+"/SavedVariables/SyncForever.lua"),
		"the in-game note should be in my account only")
	e.out.Reset()
	b.ok("sync")
	check(t, strings.Contains(e.out.String(), "Already up to date"), "the next sync wasn't quiet: %s", e.out.String())
}

func otherPeoplePlayingMakesNoBackup(t *T) {
	e := newEnv(t)
	_, b := sharedPC(e)
	b.ok("sync", core.Args{Prefer: "cloud"})
	count := len(e.snapshots())
	b.write(sisterSaved, "BartenderDB = { sister = 'played' }\n")
	b.write("WTF/Config.wtf", strings.Replace(configText("B"), `gxWindowedResolution "B"`, `gxWindowedResolution "B2"`, 1))
	e.out.Reset()
	b.ok("sync")
	check(t, len(e.snapshots()) == count, "someone else playing made a backup of mine")
	check(t, strings.Contains(e.out.String(), "Already up to date"), "it didn't say it was up to date: %s", e.out.String())
}

func myPlayingBacksUpOnlyMyAccount(t *T) {
	e := newEnv(t)
	a, b := sharedPC(e)
	b.ok("sync", core.Args{Prefer: "cloud"})
	a.write("WTF/Account/OTHER/SavedVariables/Thing.lua", "home PC's other account\n")
	a.ok("sync")
	b.ok("sync")
	b.write(binds, "binds changed at my friend's\n")
	b.ok("sync")
	names := newestNames(e)
	check(t, names[binds] == "binds changed at my friend's\n", "my change wasn't backed up")
	for name := range names {
		if name != core.ManifestName && !strings.HasPrefix(name, "WTF/Account/MYACCOUNT/") {
			t.Fatalf("the backup holds %s, which isn't my account's", name)
		}
	}
	snaps := e.snapshots()
	m, err := core.ReadManifest(snaps[len(snaps)-1])
	check(t, err == nil && m.Account == "MYACCOUNT", "the backup doesn't say whose it is")
	// Home brings it in, and keeps everything outside my account as it was.
	homeConfig := a.read("WTF/Config.wtf")
	a.ok("sync")
	check(t, a.read(binds) == "binds changed at my friend's\n", "home didn't get my change")
	check(t, a.read("WTF/Account/OTHER/SavedVariables/Thing.lua") == "home PC's other account\n",
		"home lost an account that wasn't in the backup")
	check(t, a.read("WTF/Config.wtf") == homeConfig, "home's graphics and sound changed")
	check(t, a.exists("Interface/AddOns/Bartender/Bartender.lua"), "home lost its addons")
}

func choosingTheAccountKeepsThePCInStep(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	b.write(sisterSaved, "BartenderDB = { sister = true }\n")
	b.ok("sync")
	b.ok("set", core.Args{Option: "account", Value: "MYACCOUNT"})
	e.out.Reset()
	b.ok("sync")
	check(t, strings.Contains(e.out.String(), "Already up to date"), "choosing the account made a sync necessary: %s", e.out.String())
	b.ok("status")
	check(t, strings.Contains(e.out.String(), "MYACCOUNT only"), "status doesn't say whose settings are synced: %s", e.out.String())
	b.ok("set", core.Args{Option: "account", Value: "everyone"})
	check(t, b.session().Cfg.Account == "", "couldn't go back to everyone's settings")
}

func aWrongAccountRestoresNothing(t *T) {
	e := newEnv(t)
	_, b := sharedPC(e)
	b.ok("sync", core.Args{Prefer: "cloud"})
	b.write(binds, "binds at my friend's\n")
	b.ok("sync") // a backup of MYACCOUNT only
	c := e.makePC("C", true, false)
	c.setup(core.Setup{NoAddon: true, Account: "SOMEONEELSE"})
	before := tree(c.game)
	err := c.refused("restore")
	check(t, strings.Contains(err.Error(), "MYACCOUNT") && strings.Contains(err.Error(), "SOMEONEELSE"),
		"the message doesn't say which accounts: %v", err)
	same(t, tree(c.game), before, "a restore of the wrong account changed files")
	for _, bad := range []string{"../x", `a\b`, "SavedVariables", ".."} {
		if _, err := core.CheckAccount(bad); err == nil {
			t.Fatalf("%q was accepted as an account name", bad)
		}
	}
}

func restoringSomePartsOnASharedPC(t *T) {
	e := newEnv(t)
	_, b := sharedPC(e)
	b.ok("sync", core.Args{Prefer: "cloud"})
	err := b.refused("restore", core.Args{Only: "sound"})
	check(t, strings.Contains(err.Error(), "shared by everyone"), "the message doesn't explain: %v", err)
	b.ok("restore", core.Args{Only: "addon-settings"})
	check(t, b.read(sisterSaved) == "BartenderDB = { sister = true }\n", "the other account's settings were touched")
}

func accountsAreListedNewestFirst(t *T) {
	e := newEnv(t)
	b := e.makePC("B", true, false)
	b.write(sisterSaved, "BartenderDB = {}\n")
	b.write("WTF/Account/SavedVariables/Blizzard.lua", "shared\n")
	setAge(t, b.path(sisterSaved), -3600)
	got := core.AccountsIn(b.wtf)
	check(t, len(got) == 2 && got[0] == "MYACCOUNT" && got[1] == "SISTER", "accounts listed: %v", got)
}

func setAge(t *T, path string, seconds int) {
	when := time.Now().Add(time.Duration(seconds) * time.Second)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatalf("can't set the time of %s: %v", path, err)
	}
}
