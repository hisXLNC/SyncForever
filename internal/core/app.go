// Package core holds all of SyncForever's sync logic. It has no user interface of its own.
package core

import (
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	CloudSubdir  = "SyncForever"
	ManifestName = "_syncforever_manifest.json"
	AddonName    = "SyncForever"
	DefaultKeep  = 7
)

// SyncError is a problem to show the player as-is, as opposed to a bug.
type SyncError struct{ Msg string }

func (e *SyncError) Error() string { return e.Msg }

func errf(format string, args ...any) error { return &SyncError{fmt.Sprintf(format, args...)} }

// Proc is one running program.
type Proc struct {
	PID     int
	Command string
}

// Choice is one answer to a question put to the player.
type Choice struct{ Key, Label string }

// App is one PC's copy of SyncForever. Everything that tests need to replace is a field.
type App struct {
	Home          string // where this PC's setup and safety copies live
	Out           io.Writer
	Ask           func(prompt string, choices []Choice) (string, error)
	ListProcesses func() ([]Proc, error)
	Settle        time.Duration // how long settings must be untouched before they are read
	PollEvery     time.Duration // how often to look for the game while waiting
	Windows, Mac  bool
	AddonFS       fs.FS // contains the SyncForever addon folder

	// Hooks used only by the checks.
	AfterSnapshot func()
	CopyHook      func(name string, dst io.Writer, src io.Reader) (int64, error)

	cancel chan struct{}
}

// NewApp returns an App for the real PC.
func NewApp() *App {
	home := os.Getenv("SYNCFOREVER_HOME")
	if home == "" {
		user, _ := os.UserHomeDir()
		home = filepath.Join(user, ".syncforever")
	}
	a := &App{Home: home, Out: os.Stdout, Settle: 4 * time.Second, PollEvery: 4 * time.Second,
		Windows: runtime.GOOS == "windows", Mac: runtime.GOOS == "darwin", cancel: make(chan struct{}, 1)}
	a.ListProcesses = a.systemProcesses
	a.Ask = func(prompt string, _ []Choice) (string, error) {
		return "", errf("A choice is needed but there is no one to ask: %s", prompt)
	}
	return a
}

func (a *App) say(format string, args ...any) { fmt.Fprintf(a.Out, format+"\n", args...) }

func (a *App) ConfigFile() string   { return filepath.Join(a.Home, "config.json") }
func (a *App) stateFile() string    { return filepath.Join(a.Home, "state.json") }
func (a *App) LocalBackups() string { return filepath.Join(a.Home, "local-backups") }

// LocalCopies is where this PC keeps its own copies of the backups it makes.
func (a *App) LocalCopies() string { return filepath.Join(a.Home, "local-copies") }
func (a *App) webdavCache() string { return filepath.Join(a.Home, "webdav-cache") }

// CancelWait stops a Play that is waiting for the game.
func (a *App) CancelWait() {
	select {
	case a.cancel <- struct{}{}:
	default:
	}
}

func (a *App) clearCancel() {
	select {
	case <-a.cancel:
	default:
	}
}

// sleepOrCancel waits and reports whether the wait was cancelled.
func (a *App) sleepOrCancel(d time.Duration) bool {
	select {
	case <-a.cancel:
		return true
	case <-time.After(d):
		return false
	}
}

// ---------------------------------------------------------------- stored files

// WebDAV describes a private cloud such as a Synology NAS.
type WebDAV struct {
	URL        string `json:"url"`
	User       string `json:"user"`
	Password   string `json:"password"`
	PinnedCert string `json:"pinned_cert"`
}

// Config is this PC's setup.
type Config struct {
	WowDir    string  `json:"wow_dir"`
	PCName    string  `json:"pc_name"`
	Storage   string  `json:"storage"` // "folder" or "webdav"
	CloudDir  string  `json:"cloud_dir"`
	WtfDir    string  `json:"wtf_dir,omitempty"`
	AddonsDir string  `json:"addons_dir,omitempty"`
	WebDAV    *WebDAV `json:"webdav,omitempty"`
	// Account is the WoW account (its folder in WTF\Account) of the person using SyncForever
	// on a PC several people play on. Only that account's settings are synced then. Empty means
	// the whole settings folder.
	Account string `json:"account,omitempty"`
	// LocalKeep is how many of its own backups this PC also keeps on itself, apart from the
	// ones kept in the cloud. 0 keeps none.
	LocalKeep int `json:"local_keep,omitempty"`
	// Extra is a second place this PC also copies its backups to, or nil.
	Extra *Place `json:"extra,omitempty"`
}

// LoadConfig returns this PC's setup, or nil if there is none yet.
func (a *App) LoadConfig() *Config {
	var cfg Config
	if !readJSON(a.ConfigFile(), &cfg) || cfg.WowDir == "" {
		return nil
	}
	if cfg.Storage == "" {
		cfg.Storage = "folder"
	}
	return &cfg
}

// Options are the choices shared by all PCs; they are stored with the backups.
type Options struct {
	Keep          int
	AddonSettings bool
	GameSettings  bool
	Graphics      bool
	Sound         bool
	AddonFiles    bool
	// AddonList is the list of which addons are on for each character (AddOns.txt), and
	// GameCaches the game's own caches of what it also keeps on its server (keybinds, macros,
	// chat and layout). Both are off unless chosen: restoring old copies of them goes wrong.
	AddonList  bool
	GameCaches bool
	// Addons are the only addons synced (their settings, and the addons themselves if installed
	// addons are synced). Empty means every addon.
	Addons []string
	// Main is the PC every other PC takes its settings from. Empty means no main PC: changes
	// made on any PC reach the others.
	Main string
	// Every is how often a backup is kept: "" for every sync, or "hour", "day" or "week", when a
	// later backup from the same PC in the same period replaces the earlier one.
	Every string
	// Pace is how often a backup is made by itself: "" every time the game closes, "day" or
	// "week" at most once a day or week. In between, changes stay on the PC. Sync now always backs up.
	Pace string
}

// The switches, by the name used with the 'set' command, in display order.
var OptionNames = []string{"addon-settings", "game-settings", "graphics", "sound", "addon-files", "addon-list", "game-caches"}

var optionKeys = map[string]string{
	"addon-settings": "include_addon_settings", "game-settings": "include_game_settings",
	"graphics": "include_graphics", "sound": "include_sound", "addon-files": "include_addons",
	"addon-list": "include_addon_list", "game-caches": "include_game_caches",
}

// OptInPart says whether a part is off unless chosen, even in a restore: a restore leaves it
// alone unless it is ticked.
func OptInPart(name string) bool { return name == "addon-list" || name == "game-caches" }

var optionAliases = map[string]string{
	"addons": "addon-files", "addonsettings": "addon-settings", "gamesettings": "game-settings",
	"wow-settings": "game-settings", "addon-install": "addon-files", "audio": "sound",
	"addons.txt": "addon-list", "enabled-addons": "addon-list", "caches": "game-caches", "game-cache": "game-caches",
}

var OptionHelp = map[string]string{
	"addon-settings": "every addon's saved settings (the SavedVariables files)",
	"game-settings":  "the game's own settings: keybinds, macros, interface options, chat and layout",
	"graphics":       "resolution, quality and display settings (from Config.wtf)",
	"sound":          "volume levels and sound options (from Config.wtf)",
	"addon-files":    "the addons themselves, so a new PC needs no addon installs (much larger backups)",
	"addon-list":     "which addons are on for each character (AddOns.txt); off unless you choose it",
	"game-caches":    "advanced: the game's caches of keybinds, macros, chat and layout, which it also keeps on its server; off unless you choose it",
}

// OptionLabel names each part in plain words.
var OptionLabel = map[string]string{
	"addon-settings": "addon settings", "game-settings": "WoW settings", "graphics": "graphics",
	"sound": "sound", "addon-files": "installed addons", "addon-list": "the list of which addons are on",
	"game-caches": "game caches",
}

func defaultOptions() Options {
	return Options{Keep: DefaultKeep, AddonSettings: true, GameSettings: true}
}

// Map gives the switches under the names they are stored by.
func (o Options) Map() map[string]bool {
	return map[string]bool{"include_addon_settings": o.AddonSettings, "include_game_settings": o.GameSettings,
		"include_graphics": o.Graphics, "include_sound": o.Sound, "include_addons": o.AddonFiles,
		"include_addon_list": o.AddonList, "include_game_caches": o.GameCaches}
}

func optionsFromMap(m map[string]bool, base Options) Options {
	set := func(key string, target *bool) {
		if v, ok := m[key]; ok {
			*target = v
		}
	}
	set("include_addon_settings", &base.AddonSettings)
	set("include_game_settings", &base.GameSettings)
	// Older versions had one switch for the whole Config.wtf file, graphics and sound together.
	_, hasGraphics := m["include_graphics"]
	_, hasSound := m["include_sound"]
	if !hasGraphics && !hasSound {
		set(legacyConfigKey, &base.Graphics)
		set(legacyConfigKey, &base.Sound)
	}
	set("include_graphics", &base.Graphics)
	set("include_sound", &base.Sound)
	set("include_addons", &base.AddonFiles)
	set("include_addon_list", &base.AddonList)
	set("include_game_caches", &base.GameCaches)
	return base
}

// legacyConfigKey is how older versions stored the single graphics-and-sound switch.
const legacyConfigKey = "include_config_wtf"

// anyOn reports whether at least one kind of file is switched on.
func (o Options) anyOn() bool {
	return o.AddonSettings || o.GameSettings || o.Graphics || o.Sound || o.AddonFiles || o.AddonList || o.GameCaches
}

// Get reports whether the switch with the given 'set' name is on.
func (o Options) Get(name string) bool { return o.Map()[optionKeys[name]] }

func loadOptions(path string) (Options, bool) {
	opt := defaultOptions()
	var raw map[string]any
	if !readJSON(path, &raw) {
		return opt, false
	}
	flags := map[string]bool{}
	for key, value := range raw {
		switch v := value.(type) {
		case bool:
			flags[key] = v
		case float64:
			if key == "keep" && v >= 1 {
				opt.Keep = int(v)
			}
		case string:
			if key == "main_pc" {
				opt.Main = strings.TrimSpace(v)
			}
			if key == "backup_every" {
				if every, err := CheckEvery(v); err == nil {
					opt.Every = every
				}
			}
			if key == "backup_pace" {
				if pace, err := CheckPace(v); err == nil {
					opt.Pace = pace
				}
			}
		case []any:
			if key == "addons_only" {
				var names []string
				for _, item := range v {
					if name, ok := item.(string); ok {
						names = append(names, name)
					}
				}
				if list, err := CheckAddons(names); err == nil {
					opt.Addons = list
				}
			}
		}
	}
	return optionsFromMap(flags, opt), true
}

func saveOptions(path string, o Options) error {
	out := map[string]any{"keep": o.Keep}
	for key, value := range o.Map() {
		out[key] = value
	}
	if o.Main != "" {
		out["main_pc"] = o.Main
	}
	if len(o.Addons) > 0 {
		out["addons_only"] = o.Addons
	}
	if o.Every != "" {
		out["backup_every"] = o.Every
	}
	if o.Pace != "" {
		out["backup_pace"] = o.Pace
	}
	return writeJSON(path, out)
}

type state struct {
	LastHash     string          `json:"last_hash"`
	LastSnapshot string          `json:"last_snapshot"`
	Opts         map[string]bool `json:"opts"`
	Addons       []string        `json:"addons,omitempty"` // the only addons synced then; none means all
	// The last restore on this PC, for the note the in-game addon shows.
	RestoredAt     int64  `json:"restored_at,omitempty"`
	RestoredFrom   string `json:"restored_from,omitempty"`   // the PC whose backup it was
	RestoredBackup int64  `json:"restored_backup,omitempty"` // when that backup was made
}

func readJSON(path string, into any) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return json.Unmarshal(data, into) == nil
}

func writeJSON(path string, value any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---------------------------------------------------------------- small helpers

func HumanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d bytes", n)
	}
	value := float64(n)
	for _, unit := range []string{"KB", "MB", "GB"} {
		value /= 1024
		if value < 1024 || unit == "GB" {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return ""
}

func HumanAge(epoch int64) string {
	seconds := time.Now().Unix() - epoch
	if seconds < 0 {
		seconds = 0
	}
	for _, step := range []struct {
		size int64
		name string
	}{{86400, "day"}, {3600, "hour"}, {60, "minute"}} {
		if seconds >= step.size {
			count := seconds / step.size
			plural := "s"
			if count == 1 {
				plural = ""
			}
			return fmt.Sprintf("%d %s%s ago", count, step.name, plural)
		}
	}
	return "just now"
}

// WhenText is a date and time on this PC's clock, e.g. 2026-12-02 17:02.
func WhenText(epoch int64) string { return time.Unix(epoch, 0).Format("2006-01-02 15:04") }

// LongWhen is a date and time for picking a backup, e.g. Wed 2 Dec 2026, 17:02:45.
func LongWhen(epoch int64) string { return time.Unix(epoch, 0).Format("Mon 2 Jan 2006, 15:04:05") }

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9-]+`)

// SafeName turns any text into a short name usable in file names.
func SafeName(text string) string {
	name := strings.Trim(unsafeName.ReplaceAllString(text, "-"), "-")
	if name == "" {
		return "PC"
	}
	return name
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
