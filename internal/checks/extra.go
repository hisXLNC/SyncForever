package checks

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== a second place for backups

func secondFolder(e *env) string {
	folder := filepath.Join(e.tmp, "google drive")
	os.MkdirAll(folder, 0o755)
	return folder
}

func zipsInFolder(folder string) []string {
	matches, _ := filepath.Glob(filepath.Join(folder, core.CloudSubdir, "snapshots", "*.zip"))
	return matches
}

func backupsAlsoGoToASecondFolder(t *T) {
	e := newEnv(t)
	second := secondFolder(e)
	a := e.makePC("A", true, false)
	a.setup(core.Setup{NoAddon: true, Extra: &core.Place{Storage: "folder", Dir: second, Keep: 2}})
	b := e.makePC("B", true, true)
	for i := 0; i < 3; i++ {
		a.write(binds, fmt.Sprintf("binds %d\n", i))
		e.out.Reset()
		a.ok("sync")
		check(t, strings.Contains(e.out.String(), "Also backed up to"), "it didn't say it also backed up: %s", e.out.String())
	}
	check(t, len(e.snapshots()) == 3, "expected 3 backups in the main place, got %d", len(e.snapshots()))
	copies := zipsInFolder(second)
	check(t, len(copies) == 2, "expected 2 backups in the second place, got %d", len(copies))
	check(t, filepath.Base(copies[1]) == filepath.Base(e.snapshots()[2]), "the newest backup isn't in the second place")
	check(t, isFile(filepath.Join(second, core.CloudSubdir, "options.json")), "the choices weren't put in the second place")
	b.ok("sync", core.Args{Prefer: "cloud"})
	check(t, len(zipsInFolder(second)) == 2, "a PC without a second place wrote to it")

	// If the main place is lost, the second place can be chosen as the main place.
	c := e.makePC("C", true, false)
	c.setup(core.Setup{NoAddon: true, Storage: "folder", Cloud: second})
	c.ok("sync", core.Args{Prefer: "cloud"})
	check(t, c.read(binds) == "binds 2\n", "a PC using the second place didn't get the newest settings")
}

func theSecondPlaceKeepsOtherPCsBackups(t *T) {
	e := newEnv(t)
	second := secondFolder(e)
	a := e.makePC("A", true, false)
	a.setup(core.Setup{NoAddon: true, Extra: &core.Place{Storage: "folder", Dir: second, Keep: 1}})
	folder := filepath.Join(second, core.CloudSubdir, "snapshots")
	a.write(binds, "first\n")
	a.ok("sync")
	others := filepath.Join(folder, "20000101-000000_Z.zip") // another PC uses this place as its main one
	copyTo(t, zipsInFolder(second)[0], others)
	for i := 0; i < 3; i++ {
		a.write(binds, fmt.Sprintf("binds %d\n", i))
		a.ok("sync")
	}
	check(t, isFile(others), "another PC's backup in the second place was removed")
	check(t, len(zipsInFolder(second)) == 2, "expected Z's backup and A's newest, got %v", zipsInFolder(second))
}

func aSecondPlaceThatIsAwayCatchesUp(t *T) {
	e := newEnv(t)
	second := secondFolder(e)
	a := e.makePC("A", true, false)
	a.setup(core.Setup{NoAddon: true, Extra: &core.Place{Storage: "folder", Dir: second, Keep: 7}})
	a.ok("sync")
	moveDir(t, second, second+" unplugged")
	a.write(binds, "while away\n")
	e.out.Reset()
	a.ok("sync") // the backup itself still works
	check(t, strings.Contains(e.out.String(), "Couldn't also back up"), "it didn't say the second place was away: %s", e.out.String())
	check(t, len(e.snapshots()) == 2, "the backup failed because the second place was away")
	moveDir(t, second+" unplugged", second)
	a.write(binds, "back again\n")
	a.ok("sync")
	check(t, len(zipsInFolder(second)) == 3, "the backup missed while away wasn't caught up: %d", len(zipsInFolder(second)))
}

func backupsAlsoGoToANAS(t *T) {
	e := newEnv(t)
	n := newNAS(t)
	a := e.makePC("A", true, false)
	a.setup(core.Setup{NoAddon: true, Extra: &core.Place{Storage: "webdav", Keep: 2,
		WebDAV: &core.WebDAV{URL: n.address(), User: "wow", Password: "s3cret"}}})
	for i := 0; i < 3; i++ {
		a.write(binds, fmt.Sprintf("binds %d\n", i))
		a.ok("sync")
	}
	check(t, len(e.snapshots()) == 3, "expected 3 backups in the main place, got %d", len(e.snapshots()))
	check(t, len(n.named("_A.zip")) == 2, "expected 2 backups on the NAS, got %d", len(n.named("_A.zip")))
	check(t, len(n.named("options.json")) == 1, "the choices weren't put on the NAS")
	_, err := a.trySetup(core.Setup{NoAddon: true, Extra: &core.Place{Storage: "webdav",
		WebDAV: &core.WebDAV{URL: n.address(), User: "wow", Password: "wrong"}}})
	check(t, err != nil, "a wrong NAS password for the second place was accepted")
}

func aSecondPlaceIsCheckedAndKept(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	_, err := a.trySetup(core.Setup{NoAddon: true, Extra: &core.Place{Storage: "folder", Dir: e.cloud}})
	check(t, err != nil && strings.Contains(err.Error(), "already"), "the main place was accepted as the second place: %v", err)
	_, err = a.trySetup(core.Setup{NoAddon: true, Extra: &core.Place{Storage: "folder", Dir: filepath.Join(e.tmp, "nowhere")}})
	check(t, err != nil, "a folder that isn't there was accepted")
	second := secondFolder(e)
	a.setup(core.Setup{NoAddon: true, Extra: &core.Place{Storage: "folder", Dir: second, Keep: 4}})
	a.setup(core.Setup{NoAddon: true}) // saving Settings without touching it
	extra := a.session().Cfg.Extra
	check(t, extra != nil && extra.Dir == second && extra.Keep == 4, "saving Settings lost the second place: %+v", extra)
	a.setup(core.Setup{NoAddon: true, Extra: &core.Place{Storage: "none"}})
	check(t, a.session().Cfg.Extra == nil, "the second place wasn't removed")
}

func copyTo(t *T, from, to string) {
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatalf("can't read %s: %v", from, err)
	}
	writeFile(t, to, string(data))
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
