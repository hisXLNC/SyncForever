package checks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// ====================================================================== graphics and sound (Config.wtf)

// keepsOwn checks the lines in Config.wtf that must never travel between PCs.
func keepsOwn(t *T, p *pc) {
	check(t, p.cvar("accountName") == "ACC-"+p.name, "%s's account name was changed to %q", p.name, p.cvar("accountName"))
	check(t, p.cvar("Sound_OutputDriverName") == "Speakers "+p.name, "%s's speakers were changed to %q",
		p.name, p.cvar("Sound_OutputDriverName"))
}

func graphicsOption(t *T) {
	e := newEnv(t)
	a, b := e.makePC("A", true, true), e.makePC("B", true, true)
	a.ok("sync")
	e.answer = "cloud"
	b.ok("sync")
	e.answer = ""
	check(t, b.read("WTF/Config.wtf") == configText("B"), "Config.wtf changed with graphics and sound off")
	check(t, !has(newestNames(e), "WTF/Config.wtf"), "Config.wtf was copied as a whole file")
	a.set("graphics", "on")
	a.ok("sync")
	b.ok("sync")
	check(t, b.cvar("gxWindowedResolution") == "A", "graphics settings didn't travel with the option on")
	check(t, b.cvar("Sound_MasterVolume") == "B", "sound settings travelled with only graphics on")
	keepsOwn(t, b)
	b.set("graphics", "off")
	b.write("WTF/Config.wtf", "SET gxWindowedResolution \"only for B\"\n")
	b.ok("sync")
	a.ok("sync")
	check(t, a.cvar("gxWindowedResolution") == "A", "graphics settings travelled after the option was switched off")
}

func soundOption(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.set("sound", "on")
	a.ok("sync")
	b.ok("sync")
	check(t, b.cvar("Sound_MasterVolume") == "A", "sound settings didn't travel with the option on")
	check(t, b.cvar("gxWindowedResolution") == "B", "graphics settings travelled with only sound on")
	keepsOwn(t, b)
	b.write("WTF/Config.wtf", strings.Replace(b.read("WTF/Config.wtf"), `Sound_MasterVolume "A"`, `Sound_MasterVolume "0.3"`, 1))
	b.ok("sync")
	a.ok("sync")
	check(t, a.cvar("Sound_MasterVolume") == "0.3", "a volume change didn't travel back")
	keepsOwn(t, a)
}

func soundAloneCanBeSynced(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.set("sound", "on")
	a.set("addon-settings", "off")
	a.set("game-settings", "off")
	a.write("WTF/Config.wtf", strings.Replace(configText("A"), `Sound_MasterVolume "A"`, `Sound_MasterVolume "A2"`, 1))
	a.ok("sync")
	check(t, len(newestNames(e)) == 0, "files were backed up with only sound on")
	b.ok("sync")
	check(t, b.cvar("Sound_MasterVolume") == "A2", "sound settings didn't arrive on their own")
	keepsOwn(t, b)
}

func graphicsSettingsAreMergedLineByLine(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.set("graphics", "on")
	a.set("sound", "on")
	a.write("WTF/Config.wtf", configText("A")+"SET gxMaximize \"1\"\n")
	b.write("WTF/Config.wtf", strings.ReplaceAll("# my own note\n"+configText("B")+"SET gxOnlyOnB \"1\"\nSET portal \"EU\"\n", "\n", "\r\n"))
	a.ok("sync")
	b.ok("sync")
	got := b.read("WTF/Config.wtf")
	want := strings.ReplaceAll("# my own note\nSET gxWindowedResolution \"A\"\nSET accountName \"ACC-B\"\n"+
		"SET Sound_MasterVolume \"A\"\nSET Sound_OutputDriverName \"Speakers B\"\nSET portal \"EU\"\nSET gxMaximize \"1\"\n", "\n", "\r\n")
	check(t, got == want, "Config.wtf after merging:\n%q\nexpected:\n%q", got, want)
	b.ok("sync")
	check(t, b.read("WTF/Config.wtf") == want, "a second sync changed Config.wtf again")
	a.ok("sync")
	check(t, a.read("WTF/Config.wtf") == configText("A")+"SET gxMaximize \"1\"\n", "syncing back changed A's Config.wtf")
}

func graphicsFromAnOlderBackup(t *T) {
	e := newEnv(t)
	_, b := pair(e)
	b.set("graphics", "on")
	old := "SET gxWindowedResolution \"OLD\"\nSET accountName \"ACC-OLD\"\nSET Sound_MasterVolume \"OLD\"\n"
	data, _ := json.Marshal(map[string]any{"pc": "Old", "time": time.Now().Unix(), "hash": "x", "game": "_forever_",
		"roots": []string{"WTF"}, "opts": map[string]bool{"include_addon_settings": true,
			"include_game_settings": true, "include_config_wtf": true, "include_addons": false}})
	writeZip(t, filepath.Join(e.snapshotFolder(), "29990101-000000_Old.zip"), []entry{
		{"WTF/Config.wtf", old}, {saved + "/Bartender.lua", "BartenderDB = { pc = \"Old\" }\n"},
		{core.ManifestName, string(data)}})
	b.ok("sync", core.Args{Prefer: "cloud"})
	check(t, b.read(saved+"/Bartender.lua") == "BartenderDB = { pc = \"Old\" }\n", "the settings didn't arrive")
	check(t, b.cvar("gxWindowedResolution") == "OLD", "graphics from the older backup didn't arrive")
	check(t, b.cvar("Sound_MasterVolume") == "B", "sound settings changed although sound is off")
	keepsOwn(t, b)
}

func olderOptionsKeepGraphicsAndSound(t *T) {
	e := newEnv(t)
	a := e.makePC("A", true, true)
	a.ok("sync")
	options := filepath.Join(e.cloud, "SyncForever", "options.json")
	os.WriteFile(options, []byte(`{"keep": 7, "include_addon_settings": true, "include_game_settings": true,
		"include_config_wtf": true, "include_addons": false}`), 0o644)
	opt := a.session().Opt
	check(t, opt.Graphics && opt.Sound, "an older options file with graphics on didn't turn on both graphics and sound")
	os.WriteFile(options, []byte(`{"keep": 7, "include_config_wtf": false}`), 0o644)
	opt = a.session().Opt
	check(t, !opt.Graphics && !opt.Sound, "an older options file with graphics off turned something on")
}

func undoBringsGraphicsAndSoundBack(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.set("graphics", "on")
	a.set("sound", "on")
	b.write("WTF/Config.wtf", "SET gxOnlyOnB \"1\"\n"+configText("B"))
	a.ok("sync")
	b.ok("sync")
	check(t, b.cvar("gxWindowedResolution") == "A" && b.cvar("gxOnlyOnB") == "", "the restore didn't change Config.wtf")
	b.ok("undo")
	check(t, b.cvar("gxWindowedResolution") == "B" && b.cvar("Sound_MasterVolume") == "B" && b.cvar("gxOnlyOnB") == "1",
		"undo didn't bring graphics and sound back: %q", b.read("WTF/Config.wtf"))
	keepsOwn(t, b)
}

// pretendOlderVersionSynced rewrites a PC's sync record the way an older version, which copied
// Config.wtf as a whole file under one graphics switch, would have left it.
func pretendOlderVersionSynced(t *T, p *pc, graphics bool) {
	var names []string
	for rel := range tree(p.wtf) {
		if strings.HasSuffix(rel, ".bak") || strings.HasSuffix(rel, "SyncForever.lua") || (rel == "Config.wtf" && !graphics) {
			continue
		}
		names = append(names, "WTF/"+rel)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, arc := range names {
		data, err := os.ReadFile(filepath.Join(p.game, filepath.FromSlash(arc)))
		if err != nil {
			t.Fatalf("%v", err)
		}
		sum := sha256.Sum256(data)
		fmt.Fprintf(h, "%s\x00%s\n", arc, hex.EncodeToString(sum[:]))
	}
	statePath := filepath.Join(p.home, "state.json")
	var st map[string]any
	data, _ := os.ReadFile(statePath)
	json.Unmarshal(data, &st)
	st["last_hash"] = hex.EncodeToString(h.Sum(nil))
	st["opts"] = map[string]bool{"include_addon_settings": true, "include_game_settings": true,
		"include_config_wtf": graphics, "include_addons": false}
	data, _ = json.Marshal(st)
	os.WriteFile(statePath, data, 0o644)
}

func upgradingWithGraphicsOnAsksNothing(t *T) {
	e := newEnv(t)
	a, b := pair(e)
	syncBoth(e, a, b)
	a.set("graphics", "on")
	a.set("sound", "on")
	a.ok("sync")
	b.ok("sync")
	pretendOlderVersionSynced(t, b, true)
	a.write(saved+"/Bartender.lua", "BartenderDB = { newer = true }\n")
	a.ok("sync")
	b.ok("sync") // a question here would fail the check
	check(t, b.read(saved+"/Bartender.lua") == a.read(saved+"/Bartender.lua"), "the newer settings didn't arrive")

	pretendOlderVersionSynced(t, b, true)
	b.write(binds, "binds changed on B\n")
	a.write(saved+"/Bartender.lua", "BartenderDB = { newest = true }\n")
	a.ok("sync")
	e.answer = "local"
	asked := len(e.questions)
	b.ok("sync")
	check(t, len(e.questions) == asked+1, "edits made under the older version weren't noticed (questions: %d)", len(e.questions)-asked)
}
