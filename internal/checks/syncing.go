package checks

import (
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== syncing between PCs

func changesTravelBothWays(t *T) {
	e := newEnv(t)
	a, b := e.makePC("A", true, true), e.makePC("B", false, true)
	a.ok("sync")
	b.ok("sync")
	for _, step := range []struct {
		source, target *pc
		text           string
	}{{b, a, "from B\n"}, {a, b, "from A\n"}, {b, a, "from B again\n"}} {
		step.source.write(saved+"/Bartender.lua", step.text)
		step.source.ok("sync")
		step.target.ok("sync")
		check(t, step.target.read(saved+"/Bartender.lua") == step.text, "%q didn't reach %s", step.text, step.target.name)
	}
}

func backupsInTheSameSecondKeepTheirOrder(t *T) {
	e := newEnv(t)
	a, b := e.makePC("A", true, true), e.makePC("B", false, true)
	a.ok("sync")
	b.ok("sync")
	for i := 0; i < 4; i++ {
		first, second := b, a
		if i%2 == 1 {
			first, second = a, b
		}
		first.write(saved+"/Bartender.lua", fmt.Sprintf("edit %d\n", i))
		first.ok("sync")
		second.ok("sync")
	}
	stamps := map[string]bool{}
	var names []string
	for _, snap := range e.snapshots() {
		names = append(names, filepath.Base(snap))
		stamps[filepath.Base(snap)[:15]] = true
	}
	check(t, sort.StringsAreSorted(names), "backups are out of order: %v", names)
	check(t, len(stamps) == len(names), "two backups share a date and time: %v", names)
	check(t, a.read(saved+"/Bartender.lua") == b.read(saved+"/Bartender.lua"), "the PCs ended up different")
}

func onlyTheNewestBackupsAreKept(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("keep", core.Args{Count: 3})
	for i := 0; i < 6; i++ {
		a.write(saved+"/Bartender.lua", fmt.Sprintf("edit %d\n", i))
		a.ok("sync")
	}
	snaps := e.snapshots()
	check(t, len(snaps) == 3, "expected 3 backups, got %d", len(snaps))
	check(t, zipNames(t, snaps[2])[saved+"/Bartender.lua"] == "edit 5\n", "the newest backup isn't the newest settings")
	a.refused("keep", core.Args{Count: 0})
}

func addonsOption(t *T) {
	e := newEnv(t)
	a, b := e.makePC("A", true, true), e.makePC("B", false, true)
	a.ok("sync")
	b.ok("sync")
	check(t, !b.exists("Interface"), "addons travelled with the option off")
	a.set("addons", "on")
	a.ok("sync")
	b.ok("sync")
	check(t, b.read("Interface/AddOns/Bartender/Bartender.lua") == "-- addon code A", "the addon didn't arrive")
	check(t, !b.exists("Cache"), "something other than settings and addons travelled")
}

func theStatusNoteNeverTriggersASync(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("sync")
	a.write(saved+"/SyncForever.lua", "SyncForeverDB = { rewritten = true }\n")
	a.ok("sync")
	check(t, len(e.snapshots()) == 1, "the status note caused another backup")
}

func nothingToSyncIsReported(t *T) {
	e := newEnv(t)
	b := e.makePC("B", false, true)
	b.refused("sync")
	same(t, tree(b.game), map[string]string{"Forever.exe": "pretend game program"}, "the game folder changed")
}

// ====================================================================== choosing what to sync

const (
	binds   = saved + "/Blizzard_Console.lua" // a WoW setting that isn't one of the game's caches
	addonSV = saved + "/Bartender.lua"
	blizz   = saved + "/Blizzard_EditMode.lua"
	enabled = account + "/Realm/Char/AddOns.txt"
)

func pair(e *env) (a, b *pc) {
	a, b = e.makePC("A", true, true), e.makePC("B", true, true)
	for _, p := range []*pc{a, b} {
		p.write(blizz, "edit mode "+p.name+"\n")
		p.write(enabled, "Bartender: enabled on "+p.name+"\n")
		p.write(binds, "binds "+p.name+"\n")
	}
	return a, b
}

func syncBoth(e *env, a, b *pc) {
	a.ok("sync")
	e.answer = "cloud"
	b.ok("sync")
	e.answer = ""
}

func newestNames(e *env) map[string]string {
	snaps := e.snapshots()
	return zipNames(e.t, snaps[len(snaps)-1])
}

func has(files map[string]string, name string) bool {
	_, ok := files[name]
	return ok
}

func filesAreSortedIntoTheRightChoice(t *T) {
	for arc, expected := range map[string]string{
		"WTF/Config.wtf": "include_graphics",
		"WTF/Account/X/SavedVariables/Details.lua":            "include_addon_settings",
		"WTF/Account/X/Realm/Char/SavedVariables/Details.lua": "include_addon_settings",
		"WTF/Account/X/Realm/Char/AddOns.txt":                 "include_addon_list",
		"WTF/Account/X/SavedVariables/Blizzard_EditMode.lua":  "include_game_settings",
		"WTF/Account/X/bindings-cache.wtf":                    "include_game_caches",
		"WTF/Account/X/macros-cache.txt":                      "include_game_caches",
		"WTF/Account/X/config-cache.wtf":                      "include_game_caches",
		"WTF/Account/X/Realm/Char/layout-local.txt":           "include_game_caches",
		"AddOns/Details/Details.toc":                          "include_addons",
		"WTF/Account/X/SavedVariables/Blizzard_Console.lua":   "include_game_settings",
		"WTF/Account/X/Realm/Char/edit-mode-cache-Char.txt":   "include_game_caches",
		"WTF/Account/X/flagged-cache-x.txt":                   "include_game_caches",
	} {
		check(t, core.Category(arc) == expected, "%s was sorted under %s", arc, core.Category(arc))
	}
}

func addonSettingsOnly(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	a.set("game-settings", "off")
	syncBoth(e, a, b)
	names := newestNames(e)
	check(t, has(names, addonSV), "addon settings are missing from the backup")
	check(t, !has(names, enabled), "the list of switched-on addons is in the backup although it's off by default")
	check(t, !has(names, binds) && !has(names, blizz) && !has(names, account+"/macros-cache.txt"),
		"game settings are in the backup although switched off")
	check(t, b.read(addonSV) == a.read(addonSV), "addon settings didn't arrive")
	check(t, b.read(binds) == "binds B\n", "game settings were changed although switched off")
	check(t, b.read(blizz) == "edit mode B\n", "the game's own saved settings were changed although switched off")
	check(t, strings.Contains(b.read("WTF/Config.wtf"), `"B"`), "graphics settings were changed")
}

func gameSettingsOnly(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	a.set("addon-settings", "off")
	syncBoth(e, a, b)
	names := newestNames(e)
	check(t, has(names, binds) && has(names, blizz), "game settings are missing from the backup")
	check(t, !has(names, addonSV) && !has(names, enabled), "addon settings are in the backup although switched off")
	check(t, b.read(binds) == "binds A\n", "game settings didn't arrive")
	check(t, strings.Contains(b.read(addonSV), `pc = "B"`), "addon settings were changed although switched off")
	check(t, b.read(enabled) == "Bartender: enabled on B\n", "the list of enabled addons was changed although switched off")
}

func addonInstallsOnly(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	a.set("addon-files", "on")
	a.set("addon-settings", "off")
	a.set("game-settings", "off")
	bSettings := withoutStatus(tree(b.wtf))
	syncBoth(e, a, b)
	for name := range newestNames(e) {
		check(t, strings.HasPrefix(name, "AddOns/"), "%s is in an addons-only backup", name)
	}
	check(t, b.read("Interface/AddOns/Bartender/Bartender.lua") == "-- addon code A", "the addon didn't arrive")
	same(t, withoutStatus(tree(b.wtf)), bSettings, "settings were changed although switched off")
}

func switchingAChoiceOffRemovesNothing(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	beforeA, beforeB := withoutStatus(tree(a.wtf)), withoutStatus(tree(b.wtf))
	a.set("addon-settings", "off")
	for _, p := range []*pc{a, b, a, b} {
		p.ok("sync")
	}
	same(t, withoutStatus(tree(a.wtf)), beforeA, "switching a kind off changed files on A")
	same(t, withoutStatus(tree(b.wtf)), beforeB, "switching a kind off changed files on B")
	b.write(addonSV, "only on B now\n")
	b.write(binds, "new binds from B\n")
	b.ok("sync")
	a.ok("sync")
	check(t, a.read(binds) == "new binds from B\n", "the kind still switched on didn't travel")
	check(t, a.read(addonSV) != "only on B now\n", "the kind switched off travelled anyway")
	a.set("addon-settings", "on")
	b.ok("sync")
	a.ok("sync")
	check(t, a.read(addonSV) == "only on B now\n", "switching the kind back on didn't sync it")
}

func backupWithoutAKindNeverDeletesThatKind(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	a.set("addon-settings", "off")
	a.ok("sync")                  // this backup holds no addon settings
	a.set("addon-settings", "on") // switched back on before B has synced
	mine := func() map[string]string {
		return filter(withoutStatus(tree(b.wtf)), func(k string) bool {
			return strings.Contains(k, "SavedVariables") && !strings.Contains(k, "Blizzard_")
		})
	}
	before := mine()
	b.ok("sync", core.Args{Prefer: "cloud"})
	same(t, mine(), before, "addon settings were deleted by a backup that never contained any")
	check(t, b.read(binds) == "binds A\n", "game settings didn't arrive")
}

func atLeastOneChoiceMustStayOn(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.set("game-settings", "off")
	a.refused("set", core.Args{Option: "addon-settings", Value: "off"})
	check(t, a.session().Opt.AddonSettings, "the last kind was switched off")
	a.refused("set", core.Args{Option: "everything", Value: "on"})
	_, err := a.trySetup(core.Setup{NoAddon: true, Switches: map[string]bool{"include_addon_settings": false}})
	check(t, err != nil, "Settings allowed everything to be switched off")
}

func olderNamesForChoicesStillWork(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.set("addons", "on")
	check(t, a.session().Opt.AddonFiles, "'addons' no longer switches on syncing the addons themselves")
}

// ====================================================================== folders in other places

func customPC(e *env, name string) (*pc, string) {
	p := e.makePC(name, true, false)
	elsewhere := filepath.Join(e.tmp, "elsewhere-"+name)
	moveDir(e.t, p.wtf, filepath.Join(elsewhere, "Saved", "WTF"))
	moveDir(e.t, p.path("Interface/AddOns"), filepath.Join(elsewhere, "Mods", "AddOns"))
	p.setup(core.Setup{WtfDir: filepath.Join(elsewhere, "Saved", "WTF"), AddonsDir: filepath.Join(elsewhere, "Mods", "AddOns")})
	return p, elsewhere
}

func syncUsesTheChosenFolders(t *T) {
	e := newEnv(t)
	a, aElse := customPC(e, "A")
	b, bElse := customPC(e, "B")
	a.set("addon-files", "on")
	_, err := os.Stat(filepath.Join(aElse, "Mods", "AddOns", "SyncForever", "SyncForever.toc"))
	check(t, err == nil, "the in-game addon wasn't installed into the chosen addons folder")
	check(t, !a.exists("Interface/AddOns"), "the addon went to the standard folder")
	gameA, gameB := tree(a.game), tree(b.game)
	savedIn := func(base string) string {
		return filepath.Join(base, "Saved", "WTF", "Account", "MYACCOUNT", "SavedVariables")
	}
	writeFile(t, filepath.Join(savedIn(aElse), "Bartender.lua"), "custom A\n")
	a.ok("sync")
	e.answer = "cloud"
	b.ok("sync")
	data, _ := os.ReadFile(filepath.Join(savedIn(bElse), "Bartender.lua"))
	check(t, string(data) == "custom A\n", "settings didn't arrive in the chosen folder")
	_, err = os.Stat(filepath.Join(savedIn(bElse), "SyncForever.lua"))
	check(t, err == nil, "the status note belongs in the chosen folder")
	data, _ = os.ReadFile(filepath.Join(bElse, "Mods", "AddOns", "Bartender", "Bartender.lua"))
	check(t, string(data) == "-- addon code A", "addons didn't arrive in the chosen folder")
	same(t, tree(a.game), gameA, "A's game folder was touched although other folders were chosen")
	same(t, tree(b.game), gameB, "B's game folder was touched although other folders were chosen")
}

func onlyFoldersNamedWtfAndAddonsAreAccepted(t *T) {
	e := newEnv(t)
	p := e.makePC("A", true, false)
	documents := filepath.Join(e.tmp, "Documents")
	writeFile(t, filepath.Join(documents, "thesis.docx"), "important")
	for _, in := range []core.Setup{{WtfDir: documents}, {AddonsDir: documents},
		{WtfDir: filepath.Join(e.tmp, "missing", "WTF")}, {AddonsDir: filepath.Join(e.tmp, "missing", "AddOns")}} {
		in.NoAddon = true
		_, err := p.trySetup(in)
		check(t, err != nil, "an unsuitable folder was accepted: %s%s", in.WtfDir, in.AddonsDir)
		_, err = os.Stat(filepath.Join(p.home, "config.json"))
		check(t, err != nil, "the setup was saved although it was refused")
	}
	same(t, tree(documents), map[string]string{"thesis.docx": "important"}, "an unrelated folder was touched")
}

func standardFoldersNeedNoSetting(t *T) {
	e := newEnv(t)
	p := e.makePC("A", true, false)
	s := p.setup(core.Setup{WtfDir: p.wtf, NoAddon: true})
	check(t, s.Cfg.WtfDir == "" && s.Cfg.AddonsDir == "", "the standard folders were stored as custom ones")
	check(t, s.WtfDir() == p.wtf && s.AddonsDir() == p.path("Interface/AddOns"), "the standard folders are wrong")
}

// ====================================================================== NAS / private cloud

type fakeNAS struct {
	mu      sync.Mutex
	files   map[string][]byte
	folders map[string]bool
	server  *httptest.Server
}

func (n *fakeNAS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if r.Header.Get("Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("wow:s3cret")) {
		w.WriteHeader(401)
		return
	}
	path := r.URL.Path
	switch r.Method {
	case "MKCOL":
		path = strings.TrimRight(path, "/")
		switch {
		case !n.folders[path[:strings.LastIndex(path, "/")]]:
			w.WriteHeader(409)
		case n.folders[path]:
			w.WriteHeader(405)
		default:
			n.folders[path] = true
			w.WriteHeader(201)
		}
	case "PROPFIND":
		base := strings.TrimRight(path, "/")
		if !n.folders[base] {
			w.WriteHeader(404)
			return
		}
		body := `<?xml version="1.0"?><D:multistatus xmlns:D="DAV:"><D:response><D:href>` + base + `/</D:href></D:response>`
		for name := range n.files {
			if name[:strings.LastIndex(name, "/")] == base {
				body += "<D:response><D:href>" + name + "</D:href></D:response>"
			}
		}
		w.WriteHeader(207)
		io.WriteString(w, body+"</D:multistatus>")
	case "GET":
		if data, ok := n.files[path]; ok {
			w.Write(data)
		} else {
			w.WriteHeader(404)
		}
	case "PUT":
		data, _ := io.ReadAll(r.Body)
		n.files[path] = data
		w.WriteHeader(201)
	case "MOVE":
		target, err := url.Parse(r.Header.Get("Destination"))
		if data, ok := n.files[path]; ok && err == nil {
			n.files[target.Path] = data
			delete(n.files, path)
			w.WriteHeader(201)
		} else {
			w.WriteHeader(404)
		}
	case "DELETE":
		delete(n.files, path)
		w.WriteHeader(204)
	default:
		w.WriteHeader(405)
	}
}

func (n *fakeNAS) snapshot() map[string]string {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := map[string]string{}
	for k, v := range n.files {
		out[k] = string(v)
	}
	return out
}

func (n *fakeNAS) named(suffix string) []string {
	return keys(filter(n.snapshot(), func(k string) bool { return strings.HasSuffix(k, suffix) }))
}

func newNAS(t *T) *fakeNAS {
	n := &fakeNAS{files: map[string][]byte{}, folders: map[string]bool{"": true, "/home": true, "/home/WoW": true}}
	n.server = httptest.NewServer(n)
	t.cleanups = append(t.cleanups, n.server.Close)
	return n
}

func (n *fakeNAS) address() string { return n.server.URL + "/home/WoW" }

func nasPC(e *env, n *fakeNAS, name string, install bool) *pc {
	p := e.makePC(name, install, false)
	p.setup(core.Setup{Storage: "webdav", NoAddon: true, WebDAV: &core.WebDAV{URL: n.address(), User: "wow", Password: "s3cret"}})
	return p
}

func syncThroughANAS(t *T) {
	e := newEnv(t)
	n := newNAS(t)
	a, b := nasPC(e, n, "A", true), nasPC(e, n, "B", false)
	a.ok("sync")
	check(t, len(n.named(".zip")) == 1, "expected one backup on the NAS, got %d", len(n.named(".zip")))
	check(t, len(n.named(".partial")) == 0, "a half-uploaded file was left on the NAS")
	b.ok("sync")
	check(t, b.read(saved+"/Bartender.lua") == a.read(saved+"/Bartender.lua"), "settings didn't arrive through the NAS")
	b.write(saved+"/Bartender.lua", "from B\n")
	b.ok("sync")
	a.ok("sync")
	check(t, a.read(saved+"/Bartender.lua") == "from B\n", "changes didn't travel back through the NAS")
	check(t, len(tree(e.cloud)) == 0, "something was written to a folder although a NAS is used")
}

func optionsAndPruningReachTheNAS(t *T) {
	e := newEnv(t)
	n := newNAS(t)
	a, b := nasPC(e, n, "A", true), nasPC(e, n, "B", false)
	a.ok("keep", core.Args{Count: 2})
	for i := 0; i < 4; i++ {
		a.write(saved+"/Bartender.lua", fmt.Sprintf("edit %d\n", i))
		a.ok("sync")
	}
	check(t, len(n.named(".zip")) == 2, "expected 2 backups on the NAS, got %d", len(n.named(".zip")))
	check(t, b.session().Opt.Keep == 2, "the other PC didn't pick up the shared option")
}

func wrongPasswordOrFolderIsReportedAtSetup(t *T) {
	e := newEnv(t)
	n := newNAS(t)
	a := e.makePC("A", true, false)
	_, err := a.trySetup(core.Setup{Storage: "webdav", NoAddon: true,
		WebDAV: &core.WebDAV{URL: n.address(), User: "wow", Password: "wrong"}})
	check(t, err != nil && strings.Contains(err.Error(), "password"), "a wrong password wasn't reported: %v", err)
	_, err = a.trySetup(core.Setup{Storage: "webdav", NoAddon: true,
		WebDAV: &core.WebDAV{URL: n.server.URL + "/nowhere/else", User: "wow", Password: "s3cret"}})
	check(t, err != nil, "a folder that doesn't exist on the NAS was accepted")
	_, err = os.Stat(filepath.Join(a.home, "config.json"))
	check(t, err != nil, "the setup was saved although the NAS refused it")
}

func unreachableNASChangesNothing(t *T) {
	e := newEnv(t)
	n := newNAS(t)
	a, b := nasPC(e, n, "A", true), nasPC(e, n, "B", true)
	a.ok("sync")
	before := tree(b.game)
	n.server.Close()
	for _, command := range []string{"sync", "backup", "restore"} {
		check(t, isSyncError(b.refused(command)), "%s: no clear message when the NAS can't be reached", command)
		same(t, tree(b.game), before, command+": game files changed although the NAS couldn't be reached")
	}
}

func gameRunningBlocksNASSyncToo(t *T) {
	e := newEnv(t)
	n := newNAS(t)
	a := nasPC(e, n, "A", true)
	e.gameOn()
	files, game := n.snapshot(), tree(a.game)
	for _, command := range []string{"sync", "backup", "restore"} {
		a.refused(command)
	}
	same(t, n.snapshot(), files, "the NAS changed while the game was running")
	same(t, tree(a.game), game, "game files changed while the game was running")
}

// All lists every check in the order it is run.
func All() []Check {
	running, detect, content := "While the game runs", "Detecting the game", "What is backed up"
	restore, place, bad := "Restoring", "Restoring to the right place", "Damaged or hostile backups"
	safe := "Keeping restores safe"
	syncing, choice, custom, nas := "Syncing between PCs", "Choosing what to sync", "Folders in other places", "NAS"
	shared := "A PC several people play on"
	mainPC := "A main PC"
	copies := "Copies kept on the PC"
	second := "A second place for backups"
	addons := "Only some addons"
	every := "How often a backup is kept"
	pace := "How often to back up"
	return []Check{
		{shared, "only my account's settings are brought in", onlyMyAccountIsBroughtIn},
		{shared, "other people playing makes no backup", otherPeoplePlayingMakesNoBackup},
		{shared, "my playing backs up only my account, and home keeps the rest", myPlayingBacksUpOnlyMyAccount},
		{shared, "choosing the account keeps the PC in step", choosingTheAccountKeepsThePCInStep},
		{shared, "a backup of another account restores nothing", aWrongAccountRestoresNothing},
		{shared, "restoring some parts leaves the shared ones alone", restoringSomePartsOnASharedPC},
		{shared, "accounts are listed, the one played last first", accountsAreListedNewestFirst},
		{mainPC, "other PCs take the main PC's settings and keep their own changes to themselves", otherPCsTakeTheMainPCsSettings},
		{mainPC, "the main PC never takes another PC's settings", theMainPCNeverTakesOtherSettings},
		{mainPC, "a new main PC without a backup makes one", aMainPCWithoutABackupMakesOne},
		{mainPC, "other PCs wait for the main PC's first backup", aFollowingPCWaitsForTheMainPC},
		{mainPC, "a PC that follows the main PC can't upload a backup", aFollowingPCCantBackUp},
		{mainPC, "a picked backup stays until the main PC has new settings", aPickedBackupStaysUntilTheMainPCChanges},
		{mainPC, "an unknown main PC is refused", choosingAnUnknownMainPCIsRefused},
		{mainPC, "renaming the main PC keeps it the main PC", renamingTheMainPCKeepsIt},
		{mainPC, "a main PC works through a NAS", aMainPCThroughANAS},
		{copies, "no copies are kept on the PC unless asked", noCopiesOnThePCUnlessAsked},
		{copies, "the cloud and the PC each keep their own number of backups", theCloudAndThePCKeepTheirOwnNumber},
		{copies, "fewer copies on the PC removes the oldest", fewerCopiesOnThePCRemovesTheOldest},
		{copies, "saving Settings keeps the number on the PC", savingSettingsKeepsTheNumberOnThePC},
		{second, "backups also go to a second folder, which can become the main place", backupsAlsoGoToASecondFolder},
		{second, "other PCs' backups in the second place are never removed", theSecondPlaceKeepsOtherPCsBackups},
		{second, "a second place that was away catches up", aSecondPlaceThatIsAwayCatchesUp},
		{second, "backups also go to a NAS", backupsAlsoGoToANAS},
		{second, "the second place is checked, kept and removable", aSecondPlaceIsCheckedAndKept},
		{addons, "only the chosen addons are synced", onlyChosenAddonsAreSynced},
		{addons, "addons a backup was made without are never removed", addonsLeftOutOfABackupAreNeverRemoved},
		{addons, "modules come with their addon", modulesComeWithTheirAddon},
		{addons, "choosing addons keeps the PCs in step", choosingAddonsKeepsPCsInStep},
		{every, "one a day keeps each PC's newest of the day, and syncing still happens right away", onePerDayKeepsEachPCsNewestOfTheDay},
		{every, "every sync keeps every backup, and choosing tidies at once", everySyncKeepsEveryBackup},
		{every, "one a day applies on the PC and in the second place too", onePerDayAppliesOnThePCAndTheSecondPlaceToo},
		{every, "one a day reaches the NAS", onePerDayReachesTheNAS},
		{pace, "once a day keeps changes on the PC until a backup is due", onceADayKeepsChangesOnThePCUntilDue},
		{pace, "a backup is made when the next one is due", aBackupIsMadeWhenTheNextOneIsDue},
		{pace, "kept changes and new backups don't interrupt the player", heldChangesAndNewBackupsDontInterrupt},
		{pace, "every time the game closes is still the usual", everyTimeTheGameClosesIsStillTheUsual},
		{safe, "an empty keybindings file never replaces real ones", emptyKeybindsNeverReplaceRealOnes},
		{running, "every command refuses while the game runs", everyCommandRefusesWhileGameRuns},
		{running, "refuses when it cannot tell whether the game runs", refusesWhenItCannotTell},
		{running, "there is no override", thereIsNoOverride},
		{running, "game starting during a backup discards that backup", gameStartingDuringBackupDiscardsIt},
		{running, "settings changing during a backup discards that backup", settingsChangingDuringBackupDiscardsIt},
		{running, "game starting just before a restore writes changes nothing", gameStartingJustBeforeRestoreChangesNothing},
		{running, "waits for just-saved settings to settle", waitsForSettingsToSettle},
		{running, "watch backs up only after the game closes", watchBacksUpOnlyAfterGameCloses},
		{running, "waiting for the game can be stopped", waitingCanBeStopped},
		{detect, "Windows game names are detected", windowsGameNamesAreDetected},
		{detect, "an unusual exe in the game folder is detected", windowsUnusualExeInGameFolderIsDetected},
		{detect, "other Windows programs are not the game", windowsOtherProgramsAreNotTheGame},
		{detect, "tasklist output is parsed", tasklistOutputIsParsed},
		{detect, "Mac and Linux commands are detected", macAndLinuxCommandsAreDetected},
		{detect, "SyncForever is not mistaken for the game", ownProcessIsNotTheGame},
		{detect, "a real running program in the game folder is detected", aRealRunningProgramIsDetected},
		{detect, "game folders are found automatically", gameFoldersAreFoundAutomatically},
		{content, "a backup holds settings and nothing else", backupHoldsSettingsAndNothingElse},
		{content, "a backup never changes the game folder", backupNeverChangesTheGameFolder},
		{content, "the status note is valid and only in account folders", statusNoteIsValid},
		{content, "a round trip is byte-identical", roundtripIsByteIdentical},
		{content, "every backup carries its date and time", everyBackupCarriesItsDateAndTime},
		{content, "syncing twice changes nothing", syncingTwiceChangesNothing},
		{content, "setup installs the addon and nothing else", setupInstallsTheAddonAndNothingElse},
		{content, "the addon folder is complete", addonFolderIsComplete},
		{restore, "a restore touches only the settings folder", restoreTouchesOnlyTheSettingsFolder},
		{restore, "a new PC with its own settings is asked first", newPCWithItsOwnSettingsIsAskedFirst},
		{restore, "unsynced local changes are never overwritten silently", unsyncedLocalChangesAreNeverOverwrittenSilently},
		{restore, "a lost sync record leads to a question, not an overwrite", lostSyncRecordLeadsToAQuestion},
		{restore, "comparing shows what a restore would change", comparingShowsWhatARestoreWouldChange},
		{restore, "only the chosen parts are restored", restoreOnlySomeParts},
		{restore, "undo after restoring only some parts", undoAfterRestoringSomeParts},
		{restore, "parts that can't be restored are refused", partsThatCantBeRestoredAreRefused},
		{restore, "only the chosen addons are restored", restoreOnlySomeAddons},
		{restore, "comparing lists each addon and whether it differs", comparingListsTheAddons},
		{restore, "addons that aren't synced can't be restored", addonsThatArentSyncedCantBeRestored},
		{restore, "current settings are saved first and undo brings them back", undoBringsSettingsBack},
		{restore, "an interrupted restore can be undone completely", interruptedRestoreCanBeUndone},
		{restore, "restoring an older backup sticks", restoringAnOlderBackupSticks},
		{safe, "a full copy of WTF is saved before every restore, the newest 5 kept", restoreSavesAFullCopyFirst},
		{safe, "files changed after the backup are listed and asked about", newerFilesAreAskedAbout},
		{safe, "game caches, the addon list, .bak and .old are left alone unless chosen", cachesAndTheAddonListAreLeftAlone},
		{safe, "game caches and the addon list sync only when switched on", cachesSyncOnlyWhenSwitchedOn},
		{safe, "a dry run lists what would change and changes nothing", dryRunChangesNothing},
		{safe, "restores are recorded for the in-game addon", restoresAreRecordedForTheAddon},
		{safe, "nothing is backed up or restored while the game runs", gameRunningRefusesRestoreAndBackup},
		{restore, "files removed on one PC are removed on the other", removedFilesAreRemovedOnTheOtherPC},
		{restore, "read-only files are respected", readOnlyFilesAreRespected},
		{restore, "a missing backup folder changes nothing", missingBackupFolderChangesNothing},
		{place, "every file lands exactly where the game reads it", everyFileLandsWhereTheGameReadsIt},
		{place, "a restore never lands in another PC's or the old folder", restoreNeverLandsInTheOldFolder},
		{place, "a missing custom folder stops everything", missingCustomFolderStopsEverything},
		{place, "a folder that is not a game folder is refused", aFolderThatIsNotAGameFolderIsRefused},
		{place, "each restored file is checked after copying", eachRestoredFileIsCheckedAfterCopying},
		{place, "a backup from another game version is questioned", backupFromAnotherGameVersionIsQuestioned},
		{bad, "paths that escape the settings folder are refused", escapingPathsAreRefused},
		{bad, "a truncated backup is refused", truncatedBackupIsRefused},
		{bad, "a corrupted backup is refused", corruptedBackupIsRefused},
		{bad, "a file that is not a backup is refused", notABackupAtAllIsRefused},
		{bad, "a backup with duplicate names is refused", backupWithDuplicateNamesIsRefused},
		{bad, "half-uploaded files are ignored", halfUploadedFilesAreIgnored},
		{syncing, "changes travel both ways", changesTravelBothWays},
		{syncing, "backups made in the same second keep their order", backupsInTheSameSecondKeepTheirOrder},
		{syncing, "only the newest backups are kept", onlyTheNewestBackupsAreKept},
		{syncing, "the graphics option", graphicsOption},
		{syncing, "the sound option", soundOption},
		{syncing, "sound alone can be synced", soundAloneCanBeSynced},
		{syncing, "graphics settings are merged line by line", graphicsSettingsAreMergedLineByLine},
		{syncing, "graphics from an older version's backup", graphicsFromAnOlderBackup},
		{syncing, "an older version's options keep graphics and sound on", olderOptionsKeepGraphicsAndSound},
		{syncing, "undo brings graphics and sound back", undoBringsGraphicsAndSoundBack},
		{syncing, "upgrading with graphics on asks nothing extra", upgradingWithGraphicsOnAsksNothing},
		{syncing, "the addons option", addonsOption},
		{syncing, "the status note never triggers a sync", theStatusNoteNeverTriggersASync},
		{syncing, "nothing to sync is reported, not guessed", nothingToSyncIsReported},
		{choice, "files are sorted into the right choice", filesAreSortedIntoTheRightChoice},
		{choice, "addon settings only", addonSettingsOnly},
		{choice, "game settings only", gameSettingsOnly},
		{choice, "addon installs only", addonInstallsOnly},
		{choice, "switching a choice off removes nothing from any PC", switchingAChoiceOffRemovesNothing},
		{choice, "a backup made without a kind never deletes that kind", backupWithoutAKindNeverDeletesThatKind},
		{choice, "at least one choice must stay on", atLeastOneChoiceMustStayOn},
		{choice, "older names for choices still work", olderNamesForChoicesStillWork},
		{custom, "sync uses the chosen folders", syncUsesTheChosenFolders},
		{custom, "only folders named WTF and AddOns are accepted", onlyFoldersNamedWtfAndAddonsAreAccepted},
		{custom, "standard folders need no setting", standardFoldersNeedNoSetting},
		{nas, "sync through a NAS", syncThroughANAS},
		{nas, "options and pruning reach the NAS", optionsAndPruningReachTheNAS},
		{nas, "a wrong password or folder is reported at setup", wrongPasswordOrFolderIsReportedAtSetup},
		{nas, "an unreachable NAS changes nothing", unreachableNASChangesNothing},
		{nas, "the game running blocks NAS sync too", gameRunningBlocksNASSyncToo},
	}
}
