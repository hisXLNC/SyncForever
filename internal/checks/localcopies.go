package checks

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== copies kept on this PC

func localCopies(p *pc) []string {
	matches, _ := filepath.Glob(filepath.Join(p.home, "local-copies", "*.zip"))
	return matches
}

func noCopiesOnThePCUnlessAsked(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("sync")
	check(t, len(e.snapshots()) == 1, "expected one backup")
	check(t, len(localCopies(a)) == 0, "a copy was kept on the PC without being asked")
}

func theCloudAndThePCKeepTheirOwnNumber(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	a.set("keep", "3")
	a.set("keep-local", "7")
	for i := 0; i < 9; i++ {
		a.write(binds, fmt.Sprintf("binds %d\n", i))
		a.ok("sync")
	}
	check(t, len(e.snapshots()) == 3, "expected 3 backups in the cloud, got %d", len(e.snapshots()))
	check(t, len(localCopies(a)) == 7, "expected 7 copies on the PC, got %d", len(localCopies(a)))
	newest := e.snapshots()[2]
	check(t, filepath.Base(localCopies(a)[6]) == filepath.Base(newest), "the newest copy on the PC isn't the newest backup")
	b.ok("sync", core.Args{Prefer: "cloud"})
	check(t, len(localCopies(b)) == 0, "B kept a copy although only A asked for them")
	check(t, b.session().Cfg.LocalKeep == 0, "keep-local reached another PC; it's this PC's own choice")

	// The copies on the PC that are no longer in the cloud can be restored.
	list, err := a.session().RestoreChoices()
	if err != nil {
		t.Fatalf("listing backups failed: %v", err)
	}
	local := 0
	oldest := ""
	for _, item := range list {
		if item.Local {
			local++
			oldest = item.Path
		}
	}
	check(t, local == 4, "expected the 4 copies that aren't in the cloud any more, got %d", local)
	e.pick = func(string, []core.Choice) string { return oldest }
	a.ok("restore", core.Args{Pick: true})
	e.pick = nil
	check(t, a.read(binds) == "binds 2\n", "the oldest copy on the PC wasn't restored: %q", a.read(binds))
	b.ok("sync")
	check(t, b.read(binds) == "binds 2\n", "the restored copy wasn't shared with the other PCs")
}

func fewerCopiesOnThePCRemovesTheOldest(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.set("keep-local", "5")
	for i := 0; i < 5; i++ {
		a.write(binds, fmt.Sprintf("binds %d\n", i))
		a.ok("sync")
	}
	newest := localCopies(a)[4]
	a.set("keep-local", "2")
	copies := localCopies(a)
	check(t, len(copies) == 2 && copies[1] == newest, "lowering the number didn't keep just the newest 2: %v", copies)
	a.set("keep-local", "0")
	check(t, len(localCopies(a)) == 0, "0 left copies on the PC")
	a.write(binds, "after\n")
	a.ok("sync")
	check(t, len(localCopies(a)) == 0, "a copy was kept although the number is 0")
	err := a.refused("set", core.Args{Option: "keep-local", Value: "-1"})
	check(t, isSyncError(err), "unclear refusal: %v", err)
}

func savingSettingsKeepsTheNumberOnThePC(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.set("keep-local", "4")
	a.setup(core.Setup{NoAddon: true})
	check(t, a.session().Cfg.LocalKeep == 4, "saving Settings again lost the number kept on this PC")
	e.out.Reset()
	a.ok("status")
	check(t, strings.Contains(e.out.String(), "Copies on this PC: 0"), "status doesn't tell the copies on this PC: %s", e.out.String())
}
