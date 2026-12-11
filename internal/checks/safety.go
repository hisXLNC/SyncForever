package checks

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/hisXLNC/SyncForever/addon"
	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== the game is running

// prepared leaves B with a newer backup waiting and an unsynced edit of its own.
func prepared(e *env) (a, b *pc) {
	a, b = e.makePC("A", true, true), e.makePC("B", true, true)
	a.ok("sync")
	e.answer = "cloud"
	b.ok("sync")
	e.answer = ""
	a.write(saved+"/Bartender.lua", "BartenderDB = { changed = true }\n")
	a.ok("sync") // a newer backup now waits for B
	b.write(saved+"/Other.lua", "local edit on B\n")
	return a, b
}

func everyCommandRefusesWhileGameRuns(t *T) {
	e := newEnv(t)
	_, b := prepared(e)
	e.gameOn()
	for _, c := range []struct {
		command string
		args    core.Args
	}{{"sync", core.Args{}}, {"sync", core.Args{Prefer: "cloud"}}, {"sync", core.Args{Prefer: "local"}},
		{"backup", core.Args{}}, {"restore", core.Args{}}, {"restore", core.Args{Pick: true}}, {"undo", core.Args{}},
		{"play", core.Args{}}} {
		cloud, game, home := tree(e.cloud), tree(b.game), tree(b.home)
		err := b.refused(c.command, c.args)
		check(t, strings.Contains(strings.ToLower(err.Error()), "running"), "%s: wrong message: %v", c.command, err)
		same(t, tree(e.cloud), cloud, c.command+": backups changed while the game was running")
		same(t, tree(b.game), game, c.command+": game files changed while the game was running")
		same(t, tree(b.home), home, c.command+": sync records changed while the game was running")
	}
}

func refusesWhenItCannotTell(t *T) {
	e := newEnv(t)
	_, b := prepared(e)
	for _, broken := range []func(){
		func() { e.setProcs(nil, errors.New("couldn't check whether WoW is running")) },
		func() { e.setProcs(nil, nil) }, // an empty list means the check itself failed
	} {
		broken()
		for _, command := range []string{"sync", "backup", "restore", "undo"} {
			cloud, game := tree(e.cloud), tree(b.game)
			b.refused(command)
			same(t, tree(e.cloud), cloud, command+": backups changed")
			same(t, tree(b.game), game, command+": game files changed")
		}
		check(t, b.app.GameRunning(b.game), "'can't tell' must count as running")
	}
}

func thereIsNoOverride(t *T) {
	fields := reflect.TypeOf(core.Args{})
	for i := 0; i < fields.NumField(); i++ {
		name := strings.ToLower(fields.Field(i).Name)
		for _, word := range []string{"force", "override", "ignore", "skip"} {
			check(t, !strings.Contains(name, word), "commands accept an override: %s", fields.Field(i).Name)
		}
	}
}

func gameStartingDuringBackupDiscardsIt(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("sync")
	a.write(saved+"/Bartender.lua", "newer\n")
	cloud, home := tree(e.cloud), tree(a.home)
	a.app.AfterSnapshot = e.gameOn
	a.refused("sync")
	same(t, tree(e.cloud), cloud, "a backup made while the game started was kept")
	same(t, tree(a.home), home, "sync records changed")
}

func settingsChangingDuringBackupDiscardsIt(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.app.AfterSnapshot = func() { a.write(saved+"/Bartender.lua", "written by something else\n") }
	a.refused("sync")
	check(t, len(e.snapshots()) == 0, "a backup of half-changed settings was kept")
}

func gameStartingJustBeforeRestoreChangesNothing(t *T) {
	e := newEnv(t)
	_, b := prepared(e)
	before := withoutCopies(tree(b.game))
	b.app.AfterSnapshot = e.gameOn // right after the safety copy is made
	b.refused("sync", core.Args{Prefer: "cloud"})
	same(t, withoutCopies(tree(b.game)), before, "game files changed although the game had started")
}

func waitsForSettingsToSettle(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.app.Settle = 2 * time.Second
	a.write(saved+"/Bartender.lua", "just written by the exiting game\n")
	started := time.Now()
	a.ok("sync")
	check(t, time.Since(started) >= time.Second, "it didn't wait for just-saved settings to settle")
	check(t, len(e.snapshots()) == 1, "expected one backup")
}

func watchBacksUpOnlyAfterGameCloses(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("sync")
	a.write(saved+"/Bartender.lua", "changed in game\n")
	e.gameOn()
	var seen []bool
	a.app.AfterSnapshot = func() { seen = append(seen, a.app.GameRunning(a.game)) }
	timer := time.AfterFunc(500*time.Millisecond, e.gameOff)
	defer timer.Stop()
	started := time.Now()
	a.ok("watch")
	check(t, time.Since(started) >= 400*time.Millisecond, "it didn't wait for the game to close")
	check(t, reflect.DeepEqual(seen, []bool{false}), "the backup must run exactly once, after the game closed: %v", seen)
	check(t, len(e.snapshots()) == 2, "expected two backups, got %d", len(e.snapshots()))
}

func waitingCanBeStopped(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("sync")
	e.gameOn()
	cloud := tree(e.cloud)
	time.AfterFunc(200*time.Millisecond, a.app.CancelWait)
	err := a.refused("watch")
	check(t, strings.Contains(err.Error(), "Stopped waiting"), "wrong message: %v", err)
	same(t, tree(e.cloud), cloud, "something was backed up while the game was still running")
}

// ====================================================================== detecting the game

func find(e *env, names []string, windows bool, game string) string {
	if game == "" {
		game = filepath.Join(e.tmp, "World of Warcraft", "_forever_")
	}
	os.MkdirAll(game, 0o755)
	app := e.newApp(filepath.Join(e.tmp, "home-detect"))
	app.Windows = windows
	procs := make([]core.Proc, len(names))
	for i, name := range names {
		procs[i] = core.Proc{PID: 100 + i, Command: name}
	}
	app.ListProcesses = func() ([]core.Proc, error) { return procs, nil }
	name, err := app.FindGameProcess(game)
	if err != nil {
		e.t.Fatalf("detection failed: %v", err)
	}
	return name
}

func windowsGameNamesAreDetected(t *T) {
	e := newEnv(t)
	for _, name := range []string{"Wow.exe", "WOW.EXE", "WowClassic.exe", "WowForever.exe", "Wow-64.exe", "WowT.exe", "wow"} {
		check(t, find(e, []string{"explorer.exe", name}, true, "") != "", "%s was not recognised as the game", name)
	}
}

func windowsUnusualExeInGameFolderIsDetected(t *T) {
	e := newEnv(t)
	game := filepath.Join(e.tmp, "World of Warcraft", "_forever_")
	writeFile(t, filepath.Join(game, "Forever.exe"), "x")
	check(t, find(e, []string{"Forever.exe"}, true, game) != "", "a program from the game folder was not recognised")
	writeFile(t, filepath.Join(game, "SyncForever.exe"), "x") // SyncForever itself, kept next to the game
	writeFile(t, filepath.Join(game, "syncforever-cli.exe"), "x")
	check(t, find(e, []string{"SyncForever.exe", "syncforever-cli.exe"}, true, game) == "", "SyncForever mistook itself for the game")
	app := e.newApp(filepath.Join(e.tmp, "home-exe"))
	app.Windows = true
	check(t, reflect.DeepEqual(app.GameExecutables(game), []string{filepath.Join(game, "Forever.exe")}),
		"Sync & Play would start the wrong program: %v", app.GameExecutables(game))
}

func windowsOtherProgramsAreNotTheGame(t *T) {
	e := newEnv(t)
	for _, name := range []string{"explorer.exe", "chrome.exe", "Battle.net.exe", "Agent.exe", "WowUp.exe", "WowUp-CF.exe",
		"BlizzardError.exe", "python.exe", "CurseForge.exe", "wowhead_client.exe", "SyncForever.exe"} {
		check(t, find(e, []string{name}, true, "") == "", "%s was mistaken for the game", name)
	}
}

func tasklistOutputIsParsed(t *T) {
	e := newEnv(t)
	sample := "\"System Idle Process\",\"0\",\"Services\",\"0\",\"8 K\"\r\n" +
		"\"Wow.exe\",\"18332\",\"Console\",\"1\",\"2,345,678 K\"\r\n" +
		"\"Battle.net.exe\",\"7720\",\"Console\",\"1\",\"151,040 K\"\r\n\r\n"
	names := core.ParseTasklist(sample)
	check(t, reflect.DeepEqual(names, []string{"System Idle Process", "Wow.exe", "Battle.net.exe"}), "parsed as %v", names)
	check(t, find(e, names, true, "") == "Wow.exe", "Wow.exe not found in the parsed list")
	check(t, len(core.ParseTasklist("ERROR: Access denied\r\n")) == 0, "an error message was parsed as programs")
}

func macAndLinuxCommandsAreDetected(t *T) {
	e := newEnv(t)
	game := filepath.Join(e.tmp, "World of Warcraft", "_forever_")
	for _, command := range []string{game + "/World of Warcraft.app/Contents/MacOS/World of Warcraft",
		"/Applications/World of Warcraft/_retail_/World of Warcraft.app/Contents/MacOS/World of Warcraft",
		`/usr/bin/wine C:\Program Files (x86)\World of Warcraft\_forever_\Wow.exe`,
		`Z:\games\WowClassic.exe -launch`} {
		check(t, find(e, []string{"/sbin/init", command}, false, game) != "", "not recognised as the game: %s", command)
	}
	for _, command := range []string{"/usr/bin/firefox", "/Applications/Battle.net.app/Contents/MacOS/Battle.net",
		"/opt/WowUp/wowup --no-sandbox", "/bin/bash -c ls " + game + "; echo Wow.exe",
		"-zsh -c cat /games/Wow.exe.log"} {
		check(t, find(e, []string{command}, false, game) == "", "mistaken for the game: %s", command)
	}
}

func ownProcessIsNotTheGame(t *T) {
	e := newEnv(t)
	game := filepath.Join(e.tmp, "g", "_forever_")
	os.MkdirAll(game, 0o755)
	app := e.newApp(filepath.Join(e.tmp, "home-own"))
	app.Windows = false
	app.ListProcesses = func() ([]core.Proc, error) {
		return []core.Proc{{PID: os.Getpid(), Command: "syncforever setup --wow " + game}}, nil
	}
	name, err := app.FindGameProcess(game)
	check(t, err == nil && name == "", "SyncForever mistook itself for the game")
}

func gameFoldersAreFoundAutomatically(t *T) {
	e := newEnv(t)
	record := "\x0a\x03wow\x12\x2aC:/Program Files (x86)/World of Warcraft\x1a\x05_retail_\x00\x12\x1bE:\\Games\\World of Warcraft\x00D:/Other Game/Data"
	got := core.PathsInBattleNetFile([]byte(record))
	check(t, len(got) == 2 && strings.HasSuffix(got[0], "World of Warcraft") && strings.HasPrefix(got[0], "C:") &&
		strings.HasPrefix(got[1], "E:"), "Battle.net's record was read as %v", got)
	base := filepath.Join(e.tmp, "Games", "World of Warcraft")
	writeFile(t, filepath.Join(base, "_retail_", "Wow.exe"), "x")
	writeFile(t, filepath.Join(base, "_forever_", "WTF", "Config.wtf"), "x")
	writeFile(t, filepath.Join(base, "Data", "data.001"), "x")
	os.MkdirAll(filepath.Join(base, "_empty_"), 0o755)
	found := core.FlavorsIn([]string{base, base, filepath.Join(e.tmp, "missing")})
	check(t, reflect.DeepEqual(found, []string{filepath.Join(base, "_forever_"), filepath.Join(base, "_retail_")}),
		"found %v", found)
}

// aRealRunningProgramIsDetected starts a harmless program named Wow.exe from a pretend game
// folder and looks for it with the real process list.
func aRealRunningProgramIsDetected(t *T) {
	e := newEnv(t)
	app := core.NewApp()
	app.Home = filepath.Join(e.tmp, "home-real")
	game := filepath.Join(e.tmp, "World of Warcraft", "_forever_")
	os.MkdirAll(game, 0o755)
	fake := filepath.Join(game, "Wow.exe")
	var source string
	var args []string
	if runtime.GOOS == "windows" {
		root := os.Getenv("SystemRoot")
		if root == "" {
			root = `C:\Windows`
		}
		source, args = filepath.Join(root, "System32", "ping.exe"), []string{"-n", "30", "127.0.0.1"}
	} else {
		source, _ = exec.LookPath("sleep")
		if source == "" {
			source = "/bin/sleep"
		}
		args = []string{"30"}
	}
	in, err := os.Open(source)
	if err != nil {
		t.Skipf("no harmless program available to stand in for the game")
	}
	out, err := os.OpenFile(fake, os.O_CREATE|os.O_WRONLY, 0o700)
	if err == nil {
		_, err = io.Copy(out, in)
		out.Close()
	}
	in.Close()
	if err != nil {
		t.Skipf("the stand-in program could not be copied on this PC")
	}
	if name, err := app.FindGameProcess(game); err != nil || name != "" {
		t.Fatalf("reported as running before anything was started (%q, %v)", name, err)
	}
	cmd := exec.Command(fake, args...)
	if err := cmd.Start(); err != nil {
		t.Skipf("the stand-in program could not be started on this PC")
	}
	exited := make(chan struct{})
	go func() { cmd.Wait(); close(exited) }()
	stopIt := func() { cmd.Process.Kill(); <-exited }
	time.Sleep(time.Second)
	select {
	case <-exited:
		t.Skipf("the stand-in program exited immediately on this PC")
	default:
	}
	name, err := app.FindGameProcess(game)
	running := app.GameRunning(game)
	stopIt()
	check(t, err == nil && name != "", "a running Wow.exe was not detected (%v)", err)
	check(t, running, "GameRunning said no while Wow.exe was running")
	time.Sleep(500 * time.Millisecond)
	name, err = app.FindGameProcess(game)
	check(t, err == nil && name == "", "still reported as running after it was closed")
}

// ====================================================================== what is copied

func backupHoldsSettingsAndNothingElse(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("sync")
	names := zipNames(t, e.snapshots()[0]) // reading every entry also proves the file is sound
	expected := filter(tree(a.game), func(k string) bool {
		return strings.HasPrefix(k, "WTF/") && !strings.HasSuffix(k, ".bak") && k != "WTF/Config.wtf" &&
			!strings.HasSuffix(k, "SyncForever.lua") && !core.IsGameCache(k) // the game's caches are off by default
	})
	same(t, names, expected, "the backup's contents")
}

func backupNeverChangesTheGameFolder(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	before := tree(a.game)
	a.ok("sync")
	same(t, withoutStatus(tree(a.game)), before, "a backup changed the game folder")
}

func statusNoteIsValid(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("sync")
	notes := keys(filter(tree(a.game), func(k string) bool { return strings.HasSuffix(k, "SyncForever.lua") }))
	check(t, reflect.DeepEqual(notes, []string{saved + "/SyncForever.lua"}), "status notes in the wrong places: %v", notes)
	pattern := regexp.MustCompile(`^SyncForeverDB = \{\n(\t\["\w+"\] = (\d+|"[\w-]*"),\n)+\}\n$`)
	check(t, pattern.MatchString(a.read(notes[0])), "the status note isn't valid for the game to load:\n%s", a.read(notes[0]))
}

func roundtripIsByteIdentical(t *T) {
	e := newEnv(t)
	a, b := e.makePC("A", true, true), e.makePC("B", false, true)
	big := make([]byte, 300_000)
	for i := range big {
		big[i] = byte((i * 7919) >> 3)
	}
	a.write(saved+"/Big.lua", string(big))
	a.set("game-caches", "on")
	a.ok("sync")
	b.ok("sync")
	skip := func(files map[string]string) map[string]string {
		return filter(withoutStatus(files), func(k string) bool { return !strings.HasSuffix(k, ".bak") && k != "Config.wtf" })
	}
	same(t, skip(tree(b.wtf)), skip(tree(a.wtf)), "settings differ after travelling to another PC")
	_, ok := tree(b.wtf)["Account/MYACCOUNT/Ragnar\u00f6s/Th\u00f6rgrim/layout-local.txt"]
	check(t, ok, "an empty file with accented letters in its path didn't arrive")
}

func everyBackupCarriesItsDateAndTime(t *T) {
	e := newEnv(t)
	a, b := e.makePC("A", true, true), e.makePC("B", true, true)
	started := time.Now()
	a.ok("sync")
	e.answer = "cloud"
	b.ok("sync")
	local, _ := filepath.Glob(filepath.Join(b.home, "local-backups", "*.zip"))
	made := append(e.snapshots(), local...)
	check(t, len(made) == 2, "expected one backup in the cloud folder and one safety copy on B, got %d", len(made))
	near := func(when time.Time) bool { d := when.Sub(started); return d > -30*time.Second && d < 30*time.Second }
	for _, snap := range made {
		name := filepath.Base(snap)
		check(t, regexp.MustCompile(`^\d{8}-\d{6}_[AB]\.zip$`).MatchString(name), "badly named backup: %s", name)
		inName, err := time.Parse("20060102-150405", name[:15])
		check(t, err == nil && near(inName), "%s: the date and time in the name don't match the clock", name)
		m, err := core.ReadManifest(snap)
		check(t, err == nil, "%s: %v", name, err)
		info, _ := os.Stat(snap)
		check(t, near(time.Unix(m.Time, 0)) && near(info.ModTime()), "%s: date and time don't match the clock", name)
		check(t, regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d UTC$`).MatchString(m.MadeUTC), "made_utc: %s", m.MadeUTC)
		check(t, regexp.MustCompile(`^\d{4}-\d\d-\d\d \d\d:\d\d:\d\d [+-]\d{4}$`).MatchString(m.MadeLocal), "made_local: %s", m.MadeLocal)
	}
	e.out.Reset()
	a.ok("list")
	a.ok("status")
	today := regexp.MustCompile(regexp.QuoteMeta(time.Now().Format("2006-01-02")) + ` \d\d:\d\d`)
	check(t, len(today.FindAllString(e.out.String(), -1)) >= 2, "list and status don't show the date and time:\n%s", e.out.String())
}

func syncingTwiceChangesNothing(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("sync")
	game, cloud := tree(a.game), tree(e.cloud)
	for i := 0; i < 3; i++ {
		a.ok("sync")
	}
	same(t, tree(a.game), game, "the game folder changed on a repeat sync")
	same(t, tree(e.cloud), cloud, "the backups changed on a repeat sync")
}

func setupInstallsTheAddonAndNothingElse(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, false)
	before := tree(a.game)
	if _, _, err := a.app.SaveSetup(core.Setup{Wow: a.game, Storage: "folder", Cloud: e.cloud, PCName: "A"}); err != nil {
		t.Fatalf("setup failed: %v", err)
	}
	after := tree(a.game)
	var added []string
	for _, k := range keys(after) {
		if _, ok := before[k]; !ok {
			added = append(added, k)
		}
	}
	check(t, reflect.DeepEqual(added, []string{"Interface/AddOns/SyncForever/SyncForever.lua",
		"Interface/AddOns/SyncForever/SyncForever.toc"}), "setup added: %v", added)
	same(t, filter(after, func(k string) bool { _, ok := before[k]; return ok }), before, "setup changed existing files")
}

func addonFolderIsComplete(t *T) {
	toc, err := fs.ReadFile(addon.Files, "SyncForever/SyncForever.toc")
	check(t, err == nil, "the addon's .toc file is missing from the program")
	check(t, strings.Contains(string(toc), "## SavedVariables: SyncForeverDB"), "the .toc doesn't declare SyncForeverDB")
	for _, line := range strings.Split(strings.ReplaceAll(string(toc), "\r", ""), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			_, err := fs.Stat(addon.Files, "SyncForever/"+line)
			check(t, err == nil, "%s is listed in the .toc but missing", line)
		}
	}
}

// ====================================================================== restoring

func twoPCs(e *env) (a, b *pc) {
	a, b = e.makePC("A", true, true), e.makePC("B", true, true)
	a.ok("sync")
	return a, b
}

func leftovers(folder string) []string {
	return keys(filter(tree(folder), func(k string) bool {
		return strings.HasSuffix(k, ".syncforever-tmp") || strings.HasSuffix(k, ".partial")
	}))
}

func restoreTouchesOnlyTheSettingsFolder(t *T) {
	e := newEnv(t)
	a, b := twoPCs(e)
	outside, config, bak := b.outsideSettings(), b.read("WTF/Config.wtf"), b.read(saved+"/Bartender.lua.bak")
	e.answer = "cloud"
	b.ok("sync")
	same(t, b.outsideSettings(), outside, "files outside WTF were changed")
	check(t, b.read("WTF/Config.wtf") == config, "graphics settings were changed with the option off")
	check(t, b.read(saved+"/Bartender.lua.bak") == bak, "a .bak file was changed")
	check(t, b.read(saved+"/Bartender.lua") == a.read(saved+"/Bartender.lua"), "the settings didn't arrive")
	check(t, len(leftovers(e.tmp)) == 0, "temporary files were left behind: %v", leftovers(e.tmp))
}

func newPCWithItsOwnSettingsIsAskedFirst(t *T) {
	e := newEnv(t)
	_, b := twoPCs(e)
	before := tree(b.game)
	e.answer = "skip"
	b.ok("sync")
	check(t, len(e.questions) == 1, "expected exactly one question, got %d", len(e.questions))
	same(t, tree(b.game), before, "settings changed although the answer was to do nothing")
}

func unsyncedLocalChangesAreNeverOverwrittenSilently(t *T) {
	e := newEnv(t)
	a, b := twoPCs(e)
	e.answer = "cloud"
	b.ok("sync")
	a.write(saved+"/Bartender.lua", "from A\n")
	a.ok("sync")
	b.write(saved+"/Bartender.lua", "from B, not backed up\n")
	e.questions = nil
	e.answer = "skip"
	b.ok("sync")
	check(t, len(e.questions) == 1, "expected exactly one question, got %d", len(e.questions))
	check(t, b.read(saved+"/Bartender.lua") == "from B, not backed up\n", "unsynced changes were overwritten")
	e.answer = "local"
	b.ok("sync")
	e.answer = ""
	a.ok("sync")
	check(t, a.read(saved+"/Bartender.lua") == "from B, not backed up\n", "the kept settings didn't reach the other PC")
}

func lostSyncRecordLeadsToAQuestion(t *T) {
	e := newEnv(t)
	a, b := twoPCs(e)
	e.answer = "cloud"
	b.ok("sync")
	a.write(saved+"/Bartender.lua", "from A\n")
	a.ok("sync")
	b.write(saved+"/Bartender.lua", "precious\n")
	writeFile(t, filepath.Join(b.home, "state.json"), "{ not json")
	e.questions = nil
	e.answer = "skip"
	b.ok("sync")
	check(t, len(e.questions) == 1, "expected exactly one question, got %d", len(e.questions))
	check(t, b.read(saved+"/Bartender.lua") == "precious\n", "settings were overwritten after the sync record was lost")
}

func undoBringsSettingsBack(t *T) {
	e := newEnv(t)
	_, b := twoPCs(e)
	original := withoutStatus(tree(b.wtf))
	e.answer = "cloud"
	b.ok("sync")
	differ(t, withoutStatus(tree(b.wtf)), original, "the restore changed nothing")
	local, _ := filepath.Glob(filepath.Join(b.home, "local-backups", "*.zip"))
	check(t, len(local) == 1, "expected one safety copy, got %d", len(local))
	e.answer = ""
	b.ok("undo")
	same(t, withoutStatus(tree(b.wtf)), original, "undo didn't bring the settings back")
	b.ok("sync") // must not flip back to A's settings
	same(t, withoutStatus(tree(b.wtf)), original, "the next sync reversed the undo")
}

func interruptedRestoreCanBeUndone(t *T) {
	e := newEnv(t)
	a, b := twoPCs(e)
	a.write(account+"/extra-one.txt", "1")
	a.write(account+"/extra-two.txt", "2")
	a.ok("sync")
	original := withoutStatus(tree(b.wtf))
	b.app.CopyHook = func(name string, dst io.Writer, src io.Reader) (int64, error) {
		if strings.HasSuffix(name, "/extra-two.txt") { // some files are already replaced by now
			return 0, errors.New("power cut")
		}
		return io.Copy(dst, src)
	}
	err := b.run("sync", core.Args{Prefer: "cloud"})
	check(t, err != nil && !isSyncError(err), "the interrupted restore should have stopped with the fault: %v", err)
	b.app.CopyHook = nil
	differ(t, withoutStatus(tree(b.wtf)), original, "the check should have left a half-done restore")
	b.ok("undo")
	same(t, withoutStatus(tree(b.wtf)), original, "undo didn't repair a half-done restore")
}

func restoringAnOlderBackupSticks(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("sync")
	a.write(saved+"/Bartender.lua", "version two\n")
	a.ok("sync")
	oldest := e.snapshots()[0]
	dated := regexp.MustCompile(`\b\d{1,2} [A-Z][a-z]{2} \d{4}, \d\d:\d\d:\d\d\b`)
	e.pick = func(prompt string, choices []core.Choice) string {
		check(t, len(choices) == 2, "expected two backups to choose from, got %d", len(choices))
		for _, c := range choices { // every choice must show a full date and time
			check(t, dated.MatchString(c.Label), "no date and time in: %s", c.Label)
		}
		return oldest
	}
	a.ok("restore", core.Args{Pick: true})
	e.pick = nil
	check(t, strings.Contains(a.read(saved+"/Bartender.lua"), `pc = "A"`), "the older backup wasn't restored")
	a.ok("sync")
	check(t, strings.Contains(a.read(saved+"/Bartender.lua"), `pc = "A"`), "the next sync reversed the restore")
}

func removedFilesAreRemovedOnTheOtherPC(t *T) {
	e := newEnv(t)
	a, b := twoPCs(e)
	e.answer = "cloud"
	b.ok("sync")
	e.answer = ""
	os.Remove(a.path(account + "/Ragnar\u00f6s/Th\u00f6rgrim/SavedVariables/Details.lua"))
	a.ok("sync")
	b.ok("sync")
	check(t, !b.exists(account+"/Ragnar\u00f6s/Th\u00f6rgrim/SavedVariables/Details.lua"), "a file deleted on A is still on B")
	check(t, b.exists(saved+"/Bartender.lua.bak"), "a .bak file was deleted")
}

func readOnlyFilesAreRespected(t *T) {
	e := newEnv(t)
	a, b := twoPCs(e)
	e.answer = "cloud"
	b.ok("sync")
	e.answer = ""
	locked := b.write(binds, "my locked binds\n")
	b.ok("sync")
	if err := os.Chmod(locked, 0o400); err != nil {
		t.Skipf("can't mark a file read-only on this PC")
	}
	a.ok("sync")
	a.write(binds, "binds from A\n")
	a.write(saved+"/Bartender.lua", "new from A\n")
	a.ok("sync")
	b.ok("sync")
	check(t, b.read(binds) == "my locked binds\n", "a read-only file was overwritten")
	check(t, b.read(saved+"/Bartender.lua") == "new from A\n", "the other files didn't arrive")
	check(t, strings.Contains(e.out.String(), "read-only"), "the player wasn't told about the read-only file")
}

func missingBackupFolderChangesNothing(t *T) {
	e := newEnv(t)
	_, b := twoPCs(e)
	before := tree(b.game)
	os.RemoveAll(e.cloud)
	b.refused("restore")
	same(t, tree(b.game), before, "game files changed although the backups were gone")
}

// ====================================================================== restoring to the right place

func everyFileLandsWhereTheGameReadsIt(t *T) {
	e := newEnv(t)
	a, b := e.makePC("A", true, true), e.makePC("B", false, true)
	a.ok("sync")
	before := tree(e.tmp)
	b.ok("sync")
	entries := zipNames(t, e.snapshots()[len(e.snapshots())-1])
	check(t, len(entries) > 0, "the backup is empty")
	for name, data := range entries {
		check(t, b.exists(name), "%s is missing from %s", name, b.game) // "WTF/Account/..." inside B's own game folder
		check(t, b.read(name) == data, "%s arrived with different content", name)
	}
	for _, created := range keys(tree(e.tmp)) {
		if _, old := before[created]; old {
			continue
		}
		check(t, strings.HasPrefix(created, "pc-B/World of Warcraft/_forever_/WTF/") || strings.HasPrefix(created, "home-B/"),
			"a file was created outside B's settings folder: %s", created)
	}
	check(t, strings.Contains(e.out.String(), b.wtf), "the restore should say where it put things")
}

func restoreNeverLandsInTheOldFolder(t *T) {
	e := newEnv(t)
	a, b := e.makePC("A", true, true), e.makePC("B", true, true)
	a.ok("sync")
	aBefore := tree(a.game)
	moved := filepath.Join(filepath.Dir(b.game), "_forever_moved")
	e.answer = "cloud"
	b.ok("sync")
	same(t, withoutStatus(tree(a.game)), withoutStatus(aBefore), "restoring on B changed A")
	e.answer = ""
	a.write(saved+"/Bartender.lua", "after the move\n")
	a.ok("sync")
	moveDir(t, b.game, moved)
	err := b.refused("sync")
	check(t, strings.Contains(err.Error(), "missing"), "wrong message: %v", err)
	check(t, !b.exists(""), "a restore rebuilt the old game folder")
	b.setup(core.Setup{Wow: moved, NoAddon: true})
	b.ok("sync")
	data, _ := os.ReadFile(filepath.Join(moved, filepath.FromSlash(saved), "Bartender.lua"))
	check(t, string(data) == "after the move\n", "settings didn't follow the game to its new folder")
	check(t, !b.exists(""), "the old game folder came back")
}

func missingCustomFolderStopsEverything(t *T) {
	e := newEnv(t)
	b := e.makePC("B", true, false)
	a := e.makePC("A", true, true)
	a.ok("sync")
	elsewhere := filepath.Join(e.tmp, "other drive", "WTF")
	moveDir(t, b.wtf, elsewhere)
	b.setup(core.Setup{WtfDir: elsewhere, NoAddon: true})
	moveDir(t, filepath.Dir(elsewhere), filepath.Join(e.tmp, "unplugged"))
	before := tree(e.tmp)
	for _, command := range []string{"sync", "backup", "restore", "undo"} {
		check(t, isSyncError(b.refused(command)), "%s: not a clear message", command)
		same(t, tree(e.tmp), before, command+": something changed although the settings folder was missing")
	}
}

func aFolderThatIsNotAGameFolderIsRefused(t *T) {
	e := newEnv(t)
	empty := filepath.Join(e.tmp, "Downloads")
	os.MkdirAll(empty, 0o755)
	z := e.pcAt("Z")
	_, err := z.trySetup(core.Setup{Wow: empty, NoAddon: true})
	check(t, err != nil, "an empty folder was accepted as the game folder")
	check(t, len(tree(empty)) == 0, "files were created in a folder that isn't the game's")
	b, a := e.makePC("B", true, true), e.makePC("A", true, true)
	a.ok("sync")
	items, _ := os.ReadDir(b.game)
	for _, item := range items {
		os.RemoveAll(filepath.Join(b.game, item.Name()))
	}
	b.refused("sync")
	check(t, len(tree(b.game)) == 0, "settings were restored into a folder that no longer holds the game")
}

func eachRestoredFileIsCheckedAfterCopying(t *T) {
	e := newEnv(t)
	_, b := twoPCs(e)
	original := withoutStatus(tree(b.wtf))
	b.app.CopyHook = func(name string, dst io.Writer, src io.Reader) (int64, error) {
		if strings.HasSuffix(name, "/Bartender.lua") {
			io.Copy(io.Discard, src)
			n, err := dst.Write([]byte("disk fault"))
			return int64(n), err
		}
		return io.Copy(dst, src)
	}
	err := b.refused("sync", core.Args{Prefer: "cloud"})
	check(t, strings.Contains(err.Error(), "intact"), "a damaged copy wasn't noticed: %v", err)
	b.app.CopyHook = nil
	b.ok("undo")
	same(t, withoutStatus(tree(b.wtf)), original, "undo didn't bring the settings back")
}

func backupFromAnotherGameVersionIsQuestioned(t *T) {
	e := newEnv(t)
	a, b := twoPCs(e)
	snap := e.snapshots()[len(e.snapshots())-1]
	entries := zipEntries(t, snap)
	for i, item := range entries {
		if item.name == core.ManifestName {
			var manifest map[string]any
			json.Unmarshal([]byte(item.data), &manifest)
			check(t, manifest["game"] == "_forever_", "the backup doesn't record which game it came from")
			manifest["game"] = "_retail_"
			data, _ := json.Marshal(manifest)
			entries[i].data = string(data)
		}
	}
	writeZip(t, snap, entries)
	before := tree(b.game)
	e.answer = "cancel"
	b.refused("sync", core.Args{Prefer: "cloud"})
	check(t, len(e.questions) == 1 && strings.Contains(e.questions[0], "_retail_"), "no question about the other game version")
	same(t, tree(b.game), before, "settings changed although the answer was not to restore")
	e.answer = "go"
	b.ok("sync", core.Args{Prefer: "cloud"})
	check(t, b.read(saved+"/Bartender.lua") == a.read(saved+"/Bartender.lua"), "the settings didn't arrive after saying yes")
}

// ====================================================================== damaged or hostile backups

func plant(e *env, entries []entry, manifest bool) string {
	path := filepath.Join(e.snapshotFolder(), "29990101-000000_Evil.zip")
	if manifest {
		data, _ := json.Marshal(map[string]any{"pc": "Evil", "time": time.Now().Unix(), "hash": "x",
			"roots": []string{"WTF", "AddOns"}})
		entries = append(entries, entry{core.ManifestName, string(data)})
	}
	writeZip(e.t, path, entries)
	return path
}

func rejected(e *env, b *pc, what string) {
	game, everything := tree(b.game), tree(filepath.Join(e.tmp, "pc-B"))
	for _, c := range []struct {
		command string
		args    core.Args
	}{{"sync", core.Args{Prefer: "cloud"}}, {"restore", core.Args{}}} {
		err := b.run(c.command, c.args)
		check(e.t, err != nil, "%s: %s went ahead with a bad backup", what, c.command)
		check(e.t, isSyncError(err), "%s: %s stopped without a clear message: %v", what, c.command, err)
		same(e.t, tree(b.game), game, what+": game files changed")
	}
	same(e.t, tree(filepath.Join(e.tmp, "pc-B")), everything, what+": files changed")
	_, err := os.Stat(filepath.Join(e.tmp, "evil.txt"))
	check(e.t, err != nil, "%s: a file escaped the settings folder", what)
}

func escapingPathsAreRefused(t *T) {
	e := newEnv(t)
	b := e.makePC("B", true, true)
	for _, bad := range []string{"WTF/../../evil.txt", "../evil.txt", "/evil.txt", `WTF/..\..\evil.txt`, "C:/evil.txt",
		"WTF/C:evil.txt", "Interface/AddOns/x.lua", "evil.txt", "WTF//evil.txt", "WTF/./x/../../../evil.txt",
		"Data/evil.txt", "Wow.exe", `WTF\..\..\evil.txt`, "WTF/Account/../../../evil.txt", "AddOns/../../evil.txt"} {
		planted := plant(e, []entry{{"WTF/ok.txt", "ok"}, {bad, "evil"}}, true)
		rejected(e, b, bad)
		os.Remove(planted)
	}
}

func truncatedBackupIsRefused(t *T) {
	e := newEnv(t)
	a, b := e.makePC("A", true, true), e.makePC("B", true, true)
	a.ok("sync")
	good, _ := os.ReadFile(e.snapshots()[0])
	for _, cut := range []int{10, 200, len(good) - 30} {
		bad := filepath.Join(e.snapshotFolder(), "29990101-000000_Cut.zip")
		os.WriteFile(bad, good[:cut], 0o644)
		rejected(e, b, "a backup cut short")
		os.Remove(bad)
	}
}

func corruptedBackupIsRefused(t *T) {
	e := newEnv(t)
	b := e.makePC("B", true, true)
	planted := plant(e, []entry{{"WTF/Account/X/SavedVariables/a.lua", strings.Repeat("A", 5000)}}, true)
	data, _ := os.ReadFile(planted)
	position := strings.Index(string(data), "AAAA") + 100
	copy(data[position:], "ZZZZZZZZ")
	os.WriteFile(planted, data, 0o644)
	rejected(e, b, "a backup with damaged contents")
}

func notABackupAtAllIsRefused(t *T) {
	e := newEnv(t)
	b := e.makePC("B", true, true)
	junk := filepath.Join(e.snapshotFolder(), "29990101-000000_Junk.zip")
	writeFile(t, junk, "this is not a zip file")
	rejected(e, b, "a file that isn't a backup")
	os.Remove(junk)
	planted := plant(e, []entry{{"WTF/a.txt", "a"}}, false)
	rejected(e, b, "a backup without its record")
	os.Remove(planted)
	plant(e, nil, true)
	rejected(e, b, "an empty backup")
}

func backupWithDuplicateNamesIsRefused(t *T) {
	e := newEnv(t)
	b := e.makePC("B", true, true)
	plant(e, []entry{{"WTF/Account/a.lua", "1"}, {"WTF/Account/A.LUA", "2"}}, true)
	rejected(e, b, "a backup listing a file twice")
}

func halfUploadedFilesAreIgnored(t *T) {
	e := newEnv(t)
	a, b := e.makePC("A", true, true), e.makePC("B", false, true)
	a.ok("sync")
	writeFile(t, filepath.Join(e.snapshotFolder(), "29990101-000000_Other.partial"), "half a file")
	b.ok("sync")
	check(t, b.read(saved+"/Bartender.lua") == a.read(saved+"/Bartender.lua"), "the settings didn't arrive")
}
