package checks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== keeping restores safe

// The game's own caches, which it rebuilds from the server, and the list of switched-on addons.
var (
	cacheFile = account + "/config-cache.wtf"
	oldFile   = saved + "/Bartender.lua.old"
)

// oldStyleBackup plants a backup like the ones older versions made: it holds the game's caches,
// the list of switched-on addons and .bak and .old files, and was made hours ago.
func oldStyleBackup(e *env, made time.Time) string {
	data, _ := json.Marshal(map[string]any{"pc": "Old", "time": made.Unix(), "hash": "x", "game": "_forever_",
		"roots": []string{"WTF"}, "opts": map[string]bool{"include_addon_settings": true,
			"include_game_settings": true, "include_graphics": false, "include_sound": false, "include_addons": false}})
	path := filepath.Join(e.snapshotFolder(), "29990101-000000_Old.zip")
	writeZip(e.t, path, []entry{
		{addonSV, "BartenderDB = { from = \"backup\" }\n"},
		{binds, "console from the backup\n"},
		{cacheFile, "SET from \"the backup\"\n"},
		{account + "/bindings-cache.wtf", "bind W NOTHING\n"},
		{enabled, "Bartender: enabled\nAzerothGPS: disabled\n"},
		{saved + "/Bartender.lua.bak", "a .bak from the backup\n"},
		{oldFile, "an .old from the backup\n"},
		{core.ManifestName, string(data)},
	})
	return path
}

// evening makes a PC's settings look like an evening's play after the backup was made.
func evening(t *T, p *pc, when time.Time) {
	for _, rel := range []string{addonSV, binds, cacheFile, account + "/bindings-cache.wtf", enabled} {
		if !p.exists(rel) {
			p.write(rel, "")
		}
	}
	p.write(addonSV, "BartenderDB = { from = \"the evening\" }\n")
	p.write(cacheFile, "SET from \"this PC\"\n")
	p.write(enabled, "Bartender: enabled\nAzerothGPS: enabled\n")
	for _, rel := range []string{addonSV, binds, cacheFile, account + "/bindings-cache.wtf", enabled} {
		if err := os.Chtimes(p.path(rel), when, when); err != nil {
			t.Fatalf("%v", err)
		}
	}
}

// answering answers every question with the first of the given keys it offers, and notes it.
func answering(e *env, keys ...string) {
	e.questions = nil
	e.pick = func(prompt string, choices []core.Choice) string {
		e.questions = append(e.questions, prompt)
		for _, key := range keys {
			for _, c := range choices {
				if c.Key == key {
					return key
				}
			}
		}
		e.t.Fatalf("an unexpected question: %s", prompt)
		return ""
	}
}

func copiesOf(p *pc) []string {
	matches, _ := filepath.Glob(filepath.Join(p.game, core.PreRestorePrefix+"*"))
	return matches
}

func restoreSavesAFullCopyFirst(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	b.write(saved+"/NotSynced.lua.bak", "a file no part syncs\n")
	before, earlier := tree(b.wtf), len(copiesOf(b)) // the first sync on B brought A's settings in
	a.write(addonSV, "BartenderDB = { newer = true }\n")
	a.ok("sync")
	b.ok("restore")
	copies := copiesOf(b)[earlier:]
	check(t, len(copies) == 1, "expected one new full copy of WTF next to it, found %d", len(copies))
	check(t, strings.HasPrefix(filepath.Base(copies[0]), core.PreRestorePrefix+time.Now().UTC().Format("2006")) ||
		strings.HasPrefix(filepath.Base(copies[0]), core.PreRestorePrefix+time.Now().Format("2006")),
		"the copy isn't named by its date: %s", copies[0])
	same(t, tree(copies[0]), before, "the full copy of WTF")
	check(t, strings.Contains(e.out.String(), "Saved a full copy of your WTF folder first"), "the player wasn't told about the copy")
	for i := 0; i < core.PreRestoreKept+2; i++ {
		b.ok("restore")
	}
	check(t, len(copiesOf(b)) == core.PreRestoreKept, "kept %d full copies, not %d", len(copiesOf(b)), core.PreRestoreKept)
	check(t, copiesOf(b)[0] > copies[0], "the oldest copies weren't the ones removed: %v", copiesOf(b))
}

func newerFilesAreAskedAbout(t *T) {
	e := newEnv(t)
	_, b := pair(e)
	made := time.Now().Add(-10 * time.Hour)
	oldStyleBackup(e, made)
	evening(t, b, made.Add(6*time.Hour))
	before, cloud := tree(b.game), tree(e.cloud)

	answering(e, "cancel")
	b.refused("restore")
	check(t, len(e.questions) == 1 && strings.Contains(e.questions[0], "Bartender.lua"),
		"no question listing the newer files: %v", e.questions)
	same(t, tree(b.game), before, "the game folder changed although the answer was not to restore")
	same(t, tree(e.cloud), cloud, "the cloud changed although nothing was restored")

	answering(e, "go")
	b.ok("restore")
	e.pick = nil
	check(t, b.read(addonSV) == "BartenderDB = { from = \"backup\" }\n", "the settings didn't arrive after saying yes")
	copies := copiesOf(b)
	check(t, len(copies) == 1, "no full copy of WTF was made")
	check(t, readFile(t, filepath.Join(copies[0], "Account/MYACCOUNT/SavedVariables/Bartender.lua")) ==
		"BartenderDB = { from = \"the evening\" }\n", "the evening's settings aren't in the full copy")
}

func cachesAndTheAddonListAreLeftAlone(t *T) {
	e := newEnv(t)
	_, b := pair(e)
	made := time.Now().Add(-10 * time.Hour)
	oldStyleBackup(e, made)
	evening(t, b, made)
	for rel := range tree(b.wtf) { // nothing here is newer than the backup: no question
		os.Chtimes(filepath.Join(b.wtf, filepath.FromSlash(rel)), made, made)
	}
	caches, list, bak := b.read(cacheFile), b.read(enabled), b.read(saved+"/Bartender.lua.bak")
	b.ok("restore")
	check(t, b.read(addonSV) == "BartenderDB = { from = \"backup\" }\n", "addon settings didn't arrive")
	check(t, b.read(binds) == "console from the backup\n", "WoW settings didn't arrive")
	check(t, b.read(cacheFile) == caches, "a game cache was restored although Game caches is off")
	check(t, b.read(enabled) == list, "the list of switched-on addons was restored although it's off")
	check(t, b.read(saved+"/Bartender.lua.bak") == bak, "a .bak file was restored")
	check(t, !b.exists(oldFile), "an .old file was restored")

	e.out.Reset()
	b.ok("restore", core.Args{Only: "addon-list,game-caches"})
	check(t, b.read(cacheFile) == "SET from \"the backup\"\n", "the game cache wasn't restored when chosen")
	check(t, b.read(enabled) == "Bartender: enabled\nAzerothGPS: disabled\n", "the addon list wasn't restored when chosen")
	check(t, strings.Contains(e.out.String(), "AzerothGPS: on -> off"), "the player wasn't told which addons change:\n%s", e.out.String())
	check(t, b.read(saved+"/Bartender.lua.bak") == bak && !b.exists(oldFile), ".bak or .old files were restored")
}

func cachesSyncOnlyWhenSwitchedOn(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.write(account+"/bindings-cache.wtf", "binds from A\n")
	a.write(enabled, "AzerothGPS: disabled\n")
	a.ok("sync")
	b.ok("sync")
	check(t, b.read(account+"/bindings-cache.wtf") != "binds from A\n", "a game cache travelled although Game caches is off")
	check(t, b.read(enabled) != "AzerothGPS: disabled\n", "the addon list travelled although it's off")
	a.set("game-caches", "on")
	a.set("addon-list", "on")
	a.ok("sync")
	b.ok("sync")
	check(t, b.read(account+"/bindings-cache.wtf") == "binds from A\n", "the game cache didn't travel when switched on")
	check(t, b.read(enabled) == "AzerothGPS: disabled\n", "the addon list didn't travel when switched on")
}

func dryRunChangesNothing(t *T) {
	e := newEnv(t)
	_, b := pair(e)
	made := time.Now().Add(-10 * time.Hour)
	oldStyleBackup(e, made)
	evening(t, b, made.Add(6*time.Hour))
	before, cloud, home := tree(b.game), tree(e.cloud), tree(b.home)
	e.out.Reset()
	b.ok("restore", core.Args{DryRun: true, Only: "addon-settings,game-settings,addon-list"})
	same(t, tree(b.game), before, "a dry run changed the game folder")
	same(t, tree(e.cloud), cloud, "a dry run changed the cloud")
	same(t, tree(b.home), home, "a dry run changed SyncForever's own files")
	out := e.out.String()
	for _, want := range []string{"Dry run: nothing was changed", "Bartender.lua", "Blizzard_Console.lua",
		"AzerothGPS: on -> off", "changed on this PC after the backup", "game cache", ".bak and .old"} {
		check(t, strings.Contains(out, want), "the dry run doesn't mention %q:\n%s", want, out)
	}
}

func restoresAreRecordedForTheAddon(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.write(addonSV, "BartenderDB = { newer = true }\n")
	a.ok("sync")
	b.write(addonSV, "BartenderDB = { mine = true }\n")
	e.answer = "local"
	b.ok("sync")
	e.answer = ""
	older := e.snapshots()[len(e.snapshots())-2] // A's
	e.pick = func(string, []core.Choice) string { return older }
	b.ok("restore", core.Args{Pick: true})
	e.pick = nil
	note := b.read(saved + "/SyncForever.lua")
	check(t, strings.Contains(note, `["lastAction"] = "restore"`), "the in-game note doesn't say a restore happened:\n%s", note)
	check(t, strings.Contains(note, `["lastRestoreFrom"] = "A"`) && strings.Contains(note, `["lastRestoreBackup"] = `),
		"the in-game note doesn't say which backup was restored:\n%s", note)
	b.write(addonSV, "BartenderDB = { later = true }\n")
	b.ok("sync")
	note = b.read(saved + "/SyncForever.lua")
	check(t, strings.Contains(note, `["lastAction"] = "backup"`) && strings.Contains(note, `["lastRestore"] = `),
		"the last restore was forgotten after the next backup:\n%s", note)
}

func gameRunningRefusesRestoreAndBackup(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	before, copies := tree(b.game), len(copiesOf(b))
	e.gameOn()
	b.refused("restore")
	b.refused("backup")
	b.refused("restore", core.Args{DryRun: true}) // nothing changes either way, but say so plainly
	e.gameOff()
	same(t, tree(b.game), before, "settings changed while the game was running")
	check(t, len(copiesOf(b)) == copies, "a full copy was made although nothing was restored")
}

func readFile(t *T, path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return string(data)
}
