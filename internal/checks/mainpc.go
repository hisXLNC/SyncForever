package checks

import (
	"path/filepath"
	"strings"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== a main PC

// withMain sets up two PCs in step, with A as the main PC.
func withMain(e *env) (a, b *pc) {
	a, b = pair(e)
	syncBoth(e, a, b)
	a.set("main", "this")
	return a, b
}

func newestFrom(e *env) string {
	snaps := e.snapshots()
	if len(snaps) == 0 {
		return ""
	}
	return strings.TrimSuffix(strings.SplitN(filepath.Base(snaps[len(snaps)-1]), "_", 2)[1], ".zip")
}

func otherPCsTakeTheMainPCsSettings(t *T) {
	e := newEnv(t)
	a, b := withMain(e)
	count := len(e.snapshots())
	b.write(binds, "binds changed on B\n")
	e.out.Reset()
	b.ok("sync")
	check(t, len(e.snapshots()) == count, "a PC that follows the main PC uploaded its settings")
	check(t, b.read(binds) == "binds changed on B\n", "B's own change was thrown away while A had nothing new")
	check(t, strings.Contains(e.out.String(), "aren't shared"), "B didn't say its changes stay on it: %s", e.out.String())
	st, err := b.session().Status()
	check(t, err == nil && st.Main == "A" && !st.IsMain, "B's status doesn't say A is the main PC: %+v %v", st, err)

	a.write(binds, "binds changed on A\n")
	a.ok("sync")
	check(t, newestFrom(e) == "A", "the main PC's change wasn't backed up")
	b.ok("sync") // no question: the main PC wins
	check(t, b.read(binds) == "binds changed on A\n", "B didn't take the main PC's new settings")
	check(t, len(b.session().LocalBackupList()) > 0, "B's own settings weren't kept as an undo copy first")
	e.out.Reset()
	b.ok("sync")
	check(t, strings.Contains(e.out.String(), "Already up to date"), "the next sync on B wasn't quiet: %s", e.out.String())
}

func theMainPCNeverTakesOtherSettings(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	b.write(binds, "binds changed on B\n")
	b.ok("sync")
	a.write(binds, "binds changed on A\n")
	b.set("main", "A") // chosen on another PC; it applies to all of them
	e.out.Reset()
	a.ok("sync")
	check(t, a.read(binds) == "binds changed on A\n", "the main PC took another PC's settings")
	check(t, newestFrom(e) == "A", "the main PC's settings weren't backed up")
	b.ok("sync")
	check(t, b.read(binds) == "binds changed on A\n", "B didn't take the main PC's settings")
	st, _ := a.session().Status()
	check(t, st.IsMain && !st.CloudChanged && !st.LocalChanged, "the main PC's status isn't settled: %+v", st)
}

func aMainPCWithoutABackupMakesOne(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	b.ok("sync")
	e.answer = "cloud"
	a.ok("sync")
	e.answer = ""
	check(t, newestFrom(e) == "B", "expected only B's backup so far")
	a.set("main", "this")
	a.ok("sync")
	check(t, newestFrom(e) == "A", "the new main PC didn't make a backup for the others")
}

func aFollowingPCWaitsForTheMainPC(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	b.ok("sync")
	a.ok("sync", core.Args{Prefer: "cloud"})
	a.set("main", "this") // A has no backup of its own yet
	b.write(binds, "binds on B\n")
	e.out.Reset()
	b.ok("sync")
	check(t, b.read(binds) == "binds on B\n", "B changed although the main PC has no backup")
	check(t, strings.Contains(e.out.String(), "hasn't made a backup yet"), "B didn't say it waits for A: %s", e.out.String())
}

func aFollowingPCCantBackUp(t *T) {
	e := newEnv(t)
	_, b := withMain(e)
	count := len(e.snapshots())
	err := b.refused("backup")
	check(t, isSyncError(err) && strings.Contains(err.Error(), "main PC"), "unclear refusal: %v", err)
	check(t, len(e.snapshots()) == count, "a backup was made anyway")
}

func aPickedBackupStaysUntilTheMainPCChanges(t *T) {
	e := newEnv(t)
	a, b := withMain(e)
	a.write(binds, "first\n")
	a.ok("sync")
	older := e.snapshots()[len(e.snapshots())-1]
	a.write(binds, "second\n")
	a.ok("sync")
	b.ok("sync")
	check(t, b.read(binds) == "second\n", "B didn't take the main PC's newest settings")
	count := len(e.snapshots())
	e.pick = func(string, []core.Choice) string { return older }
	b.ok("restore", core.Args{Pick: true})
	e.pick = nil
	check(t, b.read(binds) == "first\n", "the picked backup wasn't restored")
	check(t, len(e.snapshots()) == count, "restoring on a PC that follows the main PC uploaded a backup")
	b.ok("sync")
	check(t, b.read(binds) == "first\n", "the next sync replaced the picked backup although the main PC had nothing new")
	a.write(binds, "third\n")
	a.ok("sync")
	b.ok("sync")
	check(t, b.read(binds) == "third\n", "B didn't take the main PC's new settings")
}

func choosingAnUnknownMainPCIsRefused(t *T) {
	e := newEnv(t)
	a, _ := withMain(e)
	err := a.refused("set", core.Args{Option: "main", Value: "Nowhere"})
	check(t, strings.Contains(err.Error(), "No PC called"), "unclear refusal: %v", err)
	check(t, a.session().Opt.Main == "A", "the main PC changed anyway")
	a.set("main", "none")
	check(t, a.session().Opt.Main == "", "the main PC wasn't turned off")
}

func renamingTheMainPCKeepsIt(t *T) {
	e := newEnv(t)
	a, b := withMain(e)
	if _, _, err := a.app.SaveSetup(core.Setup{Wow: a.game, Storage: "folder", Cloud: e.cloud, PCName: "Desktop", NoAddon: true}); err != nil {
		t.Fatalf("renaming failed: %v", err)
	}
	check(t, b.session().Opt.Main == "Desktop", "the main PC lost its place when it was renamed: %q", b.session().Opt.Main)
	a.write(binds, "from Desktop\n")
	a.ok("sync")
	b.ok("sync")
	check(t, b.read(binds) == "from Desktop\n", "B didn't take the renamed main PC's settings")
}

func aMainPCThroughANAS(t *T) {
	e := newEnv(t)
	n := newNAS(t)
	a, b := nasPC(e, n, "A", true), nasPC(e, n, "B", false)
	a.write(binds, "binds on A\n")
	a.ok("sync")
	b.ok("sync")
	b.write(binds, "binds changed on B\n")
	b.ok("sync") // B's backup is now the newest on the NAS
	a.set("main", "this")
	b.ok("sync")
	check(t, b.read(binds) == "binds on A\n", "B didn't fetch the main PC's backup from the NAS")
	check(t, len(n.named("_B.zip")) == 1, "B uploaded to the NAS although it follows the main PC")
	c := nasPC(e, n, "C", true) // new, so it has none of the backups yet; B's is the newest
	c.ok("sync")
	check(t, c.read(binds) == "binds on A\n", "a new PC didn't fetch the main PC's backup from the NAS")
}
