package checks

import (
	"os"
	"path/filepath"
	"time"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== how often to back up

func onceADayKeepsChangesOnThePCUntilDue(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.set("backup-pace", "day")
	before := len(e.snapshots())
	a.write(binds, "binds changed on A\n")
	a.ok("sync", core.Args{Auto: true})
	check(t, len(e.snapshots()) == before, "a backup was made by itself although A already backed up today")
	st, err := a.session().Status()
	check(t, err == nil && st.LocalChanged && st.NextBackup == "tomorrow",
		"Home doesn't say the changes are kept until tomorrow: %+v %v", st, err)
	b.ok("sync")
	check(t, b.read(binds) != "binds changed on A\n", "B got A's changes before A backed them up")
	a.ok("sync") // Sync now
	check(t, len(e.snapshots()) == before+1, "Sync now didn't back up straight away")
	b.ok("sync")
	check(t, b.read(binds) == "binds changed on A\n", "B didn't get A's changes after Sync now")
	check(t, b.session().Opt.Pace == "day", "the choice didn't reach the other PC")
}

func aBackupIsMadeWhenTheNextOneIsDue(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	b.write(binds, "binds from B\n")
	b.ok("sync")
	a.ok("sync", core.Args{Prefer: "cloud"})
	a.set("backup-pace", "day")
	// A's own backup was made yesterday.
	own := ownBackups(e.snapshots(), "A")
	check(t, len(own) == 1, "expected one backup from A, got %v", own)
	when, _ := time.Parse("20060102-150405", filepath.Base(own[0])[:15])
	moved := filepath.Join(filepath.Dir(own[0]), when.AddDate(0, 0, -1).Format("20060102-150405")+"_A.zip")
	if err := os.Rename(own[0], moved); err != nil {
		t.Fatalf("couldn't move A's backup to yesterday: %v", err)
	}
	a.write(binds, "binds from A today\n")
	a.ok("sync", core.Args{Auto: true})
	check(t, newestNames(e)[binds] == "binds from A today\n", "no backup was made although none was made today")
}

func heldChangesAndNewBackupsDontInterrupt(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.set("backup-pace", "day")
	b.ok("sync") // B picks up the choice
	a.write(binds, "binds kept on A\n")
	a.ok("sync", core.Args{Auto: true})
	b.write(addonSV, "bartender from B\n")
	b.ok("sync")                        // B already backed up today too, so this is Sync now
	a.ok("sync", core.Args{Auto: true}) // fails if it asks which to keep
	check(t, a.read(binds) == "binds kept on A\n", "A's changes were replaced while they waited")
	asked := len(e.questions)
	e.answer = "local"
	a.ok("sync") // Sync now asks
	e.answer = ""
	check(t, len(e.questions) == asked+1, "Sync now didn't ask which to keep")
	check(t, newestNames(e)[binds] == "binds kept on A\n", "A's kept changes weren't backed up")
}

func everyTimeTheGameClosesIsStillTheUsual(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.write(binds, "one\n")
	a.ok("sync", core.Args{Auto: true})
	a.write(binds, "two\n")
	a.ok("sync", core.Args{Auto: true})
	check(t, len(e.snapshots()) == 2, "expected a backup each time the game closes, got %d", len(e.snapshots()))
	err := a.refused("set", core.Args{Option: "backup-pace", Value: "fortnight"})
	check(t, err != nil, "a choice that doesn't exist was accepted")
}

// ====================================================================== keybindings

func emptyKeybindsNeverReplaceRealOnes(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	keys := account + "/bindings-cache.wtf"
	a.set("game-caches", "on")
	syncBoth(e, a, b)
	a.write(keys, "bind W MOVEFORWARD\n")
	a.ok("sync")
	b.ok("sync")
	check(t, b.read(keys) == "bind W MOVEFORWARD\n", "keybindings didn't travel with game caches on")
	b.write(keys, "")
	b.write(binds, "binds changed on B\n")
	b.ok("sync")
	check(t, !has(newestNames(e), keys), "an empty keybindings file was backed up")
	a.ok("sync")
	check(t, a.read(keys) == "bind W MOVEFORWARD\n", "restoring a backup without keybindings removed A's")
	check(t, a.read(binds) == "binds changed on B\n", "the rest of B's backup wasn't restored")
}
