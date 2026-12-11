package checks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== how often a backup is kept

// ownBackups lists the backups of one PC among names.
func ownBackups(names []string, pcName string) []string {
	var out []string
	for _, name := range names {
		if strings.HasSuffix(filepath.Base(name), "_"+pcName+".zip") {
			out = append(out, name)
		}
	}
	return out
}

// plantYesterday copies a backup under a name from the day before, as if it was made then.
func plantYesterday(t *T, backup string) string {
	base := filepath.Base(backup)
	when, err := time.Parse("20060102-150405", base[:15])
	if err != nil {
		t.Fatalf("odd backup name %s", base)
	}
	name := filepath.Join(filepath.Dir(backup), when.AddDate(0, 0, -1).Format("20060102-150405")+base[15:])
	data, err := os.ReadFile(backup)
	if err != nil || os.WriteFile(name, data, 0o644) != nil {
		t.Fatalf("couldn't plant %s", name)
	}
	return name
}

func onePerDayKeepsEachPCsNewestOfTheDay(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.set("backup-every", "day")
	yesterday := plantYesterday(t, ownBackups(e.snapshots(), "A")[0])
	b.ok("sync")
	b.write(binds, "binds from B\n")
	b.ok("sync")
	for i := 0; i < 3; i++ {
		a.ok("sync", core.Args{Prefer: "cloud"})
		a.write(binds, fmt.Sprintf("binds %d\n", i))
		a.ok("sync")
	}
	own := ownBackups(e.snapshots(), "A")
	check(t, len(own) == 2, "expected yesterday's and today's newest backup from A, got %d: %v", len(own), own)
	check(t, len(own) > 0 && own[0] == yesterday, "an earlier day's backup was removed")
	check(t, len(ownBackups(e.snapshots(), "B")) == 1, "B's backup of the day was removed by A's backups")
	check(t, newestNames(e)[binds] == "binds 2\n", "the newest backup isn't A's newest settings")
	b.ok("sync")
	check(t, b.read(binds) == "binds 2\n", "B didn't get A's newest settings: syncing must still happen right away")
	check(t, b.session().Opt.Every == "day", "the choice didn't reach the other PC")
}

func everySyncKeepsEveryBackup(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	for i := 0; i < 3; i++ {
		a.write(binds, fmt.Sprintf("binds %d\n", i))
		a.ok("sync")
	}
	check(t, len(e.snapshots()) == 3, "expected 3 backups with the usual choice, got %d", len(e.snapshots()))
	a.set("backup-every", "day")
	check(t, len(e.snapshots()) == 1, "choosing one a day didn't tidy today's earlier backups at once: %d left", len(e.snapshots()))
	a.set("backup-every", "sync")
	for i := 3; i < 5; i++ {
		a.write(binds, fmt.Sprintf("binds %d\n", i))
		a.ok("sync")
	}
	check(t, len(e.snapshots()) == 3, "going back to every sync didn't keep each backup, got %d", len(e.snapshots()))
	err := a.refused("set", core.Args{Option: "backup-every", Value: "fortnight"})
	check(t, err != nil, "a choice that doesn't exist was accepted")
}

func onePerDayAppliesOnThePCAndTheSecondPlaceToo(t *T) {
	e := newEnv(t)
	second := secondFolder(e)
	a := e.makePC("A", true, false)
	a.setup(core.Setup{NoAddon: true, Extra: &core.Place{Storage: "folder", Dir: second, Keep: 5}})
	a.set("keep-local", "5")
	for i := 0; i < 2; i++ {
		a.write(binds, fmt.Sprintf("binds early %d\n", i))
		a.ok("sync")
	}
	a.set("backup-every", "day")
	check(t, len(localCopies(a)) == 1, "choosing one a day didn't tidy the copies on the PC at once: %d left", len(localCopies(a)))
	for i := 0; i < 3; i++ {
		a.write(binds, fmt.Sprintf("binds %d\n", i))
		a.ok("sync")
	}
	check(t, len(localCopies(a)) == 1, "expected one copy of the day on the PC, got %d", len(localCopies(a)))
	check(t, len(zipsInFolder(second)) == 1, "expected one backup of the day in the second place, got %d", len(zipsInFolder(second)))
	newest := e.snapshots()[len(e.snapshots())-1]
	check(t, len(localCopies(a)) == 1 && filepath.Base(localCopies(a)[0]) == filepath.Base(newest), "the copy on the PC isn't the newest")
}

func onePerDayReachesTheNAS(t *T) {
	e := newEnv(t)
	n := newNAS(t)
	a, b := nasPC(e, n, "A", true), nasPC(e, n, "B", false)
	a.set("backup-every", "day")
	for i := 0; i < 3; i++ {
		a.write(saved+"/Bartender.lua", fmt.Sprintf("edit %d\n", i))
		a.ok("sync")
	}
	check(t, len(n.named(".zip")) == 1, "expected one backup of the day on the NAS, got %d", len(n.named(".zip")))
	b.ok("sync")
	check(t, b.read(saved+"/Bartender.lua") == "edit 2\n", "B didn't get the newest settings from the NAS")
}
