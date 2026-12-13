// SyncForever backs up World of Warcraft settings and addons to a cloud folder or NAS
// and restores them on another PC.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hisXLNC/SyncForever/addon"
	"github.com/hisXLNC/SyncForever/internal/checks"
	"github.com/hisXLNC/SyncForever/internal/core"
	"github.com/hisXLNC/SyncForever/internal/ui"
	"github.com/hisXLNC/SyncForever/internal/update"
)

// version is filled in when a release is built.
var version = "dev"

const usage = `SyncForever %s - keeps your WoW settings and addons the same on every PC

Start it without a command to open the window. Commands:

  play       sync, start the game, and back up when you quit
  sync       back up or restore, whichever is needed
  backup     upload this PC's settings as a new backup
  restore    replace this PC's settings with the newest backup (--pick to choose one,
             --only addon-settings,sound to restore just those parts,
             --addons DBM,ElvUI to restore just those addons,
             --dry-run to only list what it would change)
  undo       put back this PC's settings from before the last restore
  watch      the game is already running: back up when it closes
  list       show the backups
  status     show whether anything is waiting to be synced
  options    show what is synced
  set        choose what to sync:  set addon-settings|game-settings|graphics|sound|addon-files on|off
             on a PC several people play on:  set account <your WoW account>  (or: set account everyone)
             one PC all the others take their settings from:  set main this  (or a PC's name, or: set main none)
             only some addons:  set addons-only Bartender4,Details,DBM  (or: set addons-only all)
             how often to back up by itself:  set backup-pace close|day|week  (sync always backs up)
             how often a backup is kept:  set backup-every sync|hour|day|week
  keep       how many backups to keep in the cloud, for every PC:  keep 3
             and on this PC too, apart from the cloud:  set keep-local 7  (0 keeps none)
  setup      set up this PC from the terminal (setup --help lists the choices)
  selftest   check that SyncForever works on this PC, without touching the game
  version    show the version

Nothing is ever synced while the game is running.
`

var stdin = bufio.NewReader(os.Stdin)

func interactive() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func prompt(question, fallback string) string {
	if !interactive() {
		return fallback
	}
	if fallback != "" {
		fmt.Printf("%s [%s]: ", question, fallback)
	} else {
		fmt.Printf("%s: ", question)
	}
	line, _ := stdin.ReadString('\n')
	if line = strings.TrimSpace(line); line != "" {
		return line
	}
	return fallback
}

func askConsole(question string, choices []core.Choice) (string, error) {
	if !interactive() {
		return "", &core.SyncError{Msg: question + "\nRun this again with --prefer cloud or --prefer local to choose."}
	}
	fmt.Println()
	fmt.Println(question)
	for i, c := range choices {
		fmt.Printf("  %d. %s\n", i+1, c.Label)
	}
	for {
		fmt.Printf("Choose 1-%d: ", len(choices))
		line, err := stdin.ReadString('\n')
		if n, convErr := strconv.Atoi(strings.TrimSpace(line)); convErr == nil && n >= 1 && n <= len(choices) {
			return choices[n-1].Key, nil
		}
		if err != nil {
			return "", &core.SyncError{Msg: "No choice was made. Nothing was changed."}
		}
	}
}

func onOff(value string) (*bool, error) {
	switch strings.ToLower(value) {
	case "":
		return nil, nil
	case "on":
		v := true
		return &v, nil
	case "off":
		v := false
		return &v, nil
	}
	return nil, &core.SyncError{Msg: "Use on or off."}
}

// alsoPlace turns the setup flags for a second backup place into a choice; nil leaves it as it is.
func alsoPlace(old *core.Config, folder, address, user, password string, trust bool, keep int, off bool) (*core.Place, error) {
	if off {
		return &core.Place{Storage: "none"}, nil
	}
	var prev *core.Place
	if old != nil {
		prev = old.Extra
	}
	if folder == "" && address == "" {
		if prev == nil || keep == 0 {
			return nil, nil
		}
		p := *prev
		p.Keep = keep
		return &p, nil
	}
	if keep == 0 && prev != nil {
		keep = prev.Keep
	}
	if folder != "" {
		return &core.Place{Storage: "folder", Dir: folder, Keep: keep}, nil
	}
	dav := core.WebDAV{URL: address, User: user, Password: password}
	if prev != nil && prev.WebDAV != nil && strings.TrimRight(address, "/") == prev.WebDAV.URL {
		if dav.User == "" {
			dav.User = prev.WebDAV.User
		}
		if dav.Password == "" && dav.User == prev.WebDAV.User {
			dav.Password = prev.WebDAV.Password
		}
		dav.PinnedCert = prev.WebDAV.PinnedCert
	}
	if dav.Password == "" {
		dav.Password = os.Getenv("SYNCFOREVER_ALSO_WEBDAV_PASSWORD")
	}
	if trust {
		pem, fingerprint, err := core.FetchCertificate(dav.URL)
		if err != nil {
			return nil, err
		}
		dav.PinnedCert = pem
		fmt.Println("Trusting the second NAS's certificate with SHA-256 fingerprint:\n  " + fingerprint)
	}
	return &core.Place{Storage: "webdav", WebDAV: &dav, Keep: keep}, nil
}

func setup(app *core.App, args []string) error {
	fs := flag.NewFlagSet("setup", flag.ContinueOnError)
	wow := fs.String("wow", "", "game folder (the one that holds WTF and Interface)")
	cloud := fs.String("cloud", "", "folder for backups (a cloud drive folder or network share)")
	davURL := fs.String("webdav-url", "", "store backups on a NAS instead, e.g. https://nas:5006/home/WoW")
	davUser := fs.String("webdav-user", "", "NAS user name")
	davPassword := fs.String("webdav-password", "", "NAS password (or set SYNCFOREVER_WEBDAV_PASSWORD)")
	trust := fs.Bool("webdav-trust", false, "trust the certificate the NAS presents now (for self-signed certificates)")
	alsoFolder := fs.String("also-folder", "", "also copy this PC's backups to this folder, e.g. another cloud drive")
	alsoURL := fs.String("also-webdav-url", "", "also copy this PC's backups to this NAS")
	alsoUser := fs.String("also-webdav-user", "", "user name for that NAS")
	alsoPassword := fs.String("also-webdav-password", "", "password for that NAS (or set SYNCFOREVER_ALSO_WEBDAV_PASSWORD)")
	alsoTrust := fs.Bool("also-webdav-trust", false, "trust the certificate that NAS presents now (for self-signed certificates)")
	alsoKeep := fs.Int("also-keep", 0, "how many of this PC's backups to keep in that second place (default 7)")
	alsoOff := fs.Bool("also-off", false, "stop copying backups to a second place")
	name := fs.String("name", "", "name for this PC")
	auto := fs.Bool("auto", false, "find the game folder and a cloud drive folder automatically instead of asking")
	noAddon := fs.Bool("no-addon", false, "don't install the in-game addon")
	keep := fs.Int("keep", 0, "how many backups to keep in the cloud, for every PC (default 7)")
	keepLocal := fs.Int("keep-local", -1, "how many of this PC's own backups to also keep on this PC (0 for none, the default)")
	graphics := fs.String("graphics", "", "on|off: also sync graphics settings (resolution, quality, display)")
	sound := fs.String("sound", "", "on|off: also sync sound settings (volume levels, sound options)")
	addons := fs.String("addons", "", "on|off: also sync the addons themselves")
	addonSettings := fs.String("addon-settings", "", "on|off: sync addon settings (on by default)")
	gameSettings := fs.String("game-settings", "", "on|off: sync keybinds, macros and interface options (on by default)")
	wtfDir := fs.String("wtf-dir", "", "settings folder, if it is not WTF inside the game folder")
	addonsDir := fs.String("addons-dir", "", "addons folder, if it is not Interface/AddOns inside the game folder")
	account := fs.String("account", "", "sync only this WoW account (its folder in WTF/Account), for a PC several people play on; 'everyone' for the whole settings folder")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return &core.SyncError{Msg: "Run setup --help to see the choices."}
	}
	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	old := app.LoadConfig()
	in := core.Setup{Wow: *wow, Cloud: *cloud, PCName: *name, Storage: "folder", NoAddon: *noAddon, Keep: *keep,
		WtfDir: *wtfDir, AddonsDir: *addonsDir, Account: *account, Switches: map[string]bool{}}
	if given["keep-local"] {
		in.LocalKeep = keepLocal
	}
	for key, value := range map[string]string{"include_graphics": *graphics, "include_sound": *sound, "include_addons": *addons,
		"include_addon_settings": *addonSettings, "include_game_settings": *gameSettings} {
		flagValue, err := onOff(value)
		if err != nil {
			return err
		}
		if flagValue != nil {
			in.Switches[key] = *flagValue
		}
	}
	dav := core.WebDAV{}
	if old != nil {
		if in.PCName == "" {
			in.PCName = old.PCName
		}
		if !given["wtf-dir"] {
			in.WtfDir = old.WtfDir
		}
		if !given["addons-dir"] {
			in.AddonsDir = old.AddonsDir
		}
		if !given["account"] {
			in.Account = old.Account
		}
		if old.WebDAV != nil {
			dav = *old.WebDAV
		}
		if *davURL == "" && *cloud == "" {
			in.Storage = old.Storage
		}
	}
	fmt.Println("SyncForever setup")
	if in.Wow == "" {
		if old != nil {
			in.Wow = old.WowDir
		}
		found := app.DetectWowDirs()
		if len(found) > 0 {
			fmt.Println("Game folders found:")
			for _, folder := range found {
				fmt.Println("  " + folder)
			}
			if in.Wow == "" || *auto {
				in.Wow = found[0]
			}
		}
		if *auto {
			if len(found) == 0 {
				return &core.SyncError{Msg: "Couldn't find the game on this PC. Give its folder with --wow."}
			}
			fmt.Println("Using: " + in.Wow)
		} else {
			in.Wow = prompt(`Game folder (the one that holds WTF and Interface, e.g. ...\World of Warcraft\_forever_)`, in.Wow)
		}
	}
	if extra, err := alsoPlace(old, *alsoFolder, *alsoURL, *alsoUser, *alsoPassword, *alsoTrust, *alsoKeep, *alsoOff); err != nil {
		return err
	} else {
		in.Extra = extra
	}
	if *davURL != "" {
		in.Storage = "webdav"
	} else if *cloud != "" {
		in.Storage = "folder"
	}
	if in.Storage == "webdav" {
		if *davURL != "" {
			dav.URL = *davURL
		}
		if *davUser != "" {
			dav.User = *davUser
		}
		if *davPassword != "" {
			dav.Password = *davPassword
		} else if env := os.Getenv("SYNCFOREVER_WEBDAV_PASSWORD"); env != "" {
			dav.Password = env
		}
		if *trust {
			pem, fingerprint, err := core.FetchCertificate(dav.URL)
			if err != nil {
				return err
			}
			dav.PinnedCert = pem
			fmt.Println("Trusting the NAS certificate with SHA-256 fingerprint:\n  " + fingerprint)
		}
		in.WebDAV = &dav
	} else if in.Cloud == "" {
		if old != nil && old.Storage != "webdav" {
			in.Cloud = old.CloudDir
		}
		found := app.DetectCloudDirs()
		if len(found) > 0 {
			fmt.Println("Cloud drive folders found:")
			for _, folder := range found {
				fmt.Println("  " + folder)
			}
			if in.Cloud == "" {
				in.Cloud = found[0]
			}
		}
		if *auto {
			if in.Cloud == "" {
				return &core.SyncError{Msg: "Couldn't find a cloud drive folder on this PC. Give one with --cloud."}
			}
			fmt.Println("Using: " + in.Cloud)
		} else {
			in.Cloud = prompt("Folder to store backups in (any folder your cloud app keeps synced, or a network share)", in.Cloud)
		}
	}
	if in.PCName == "" {
		host, _ := os.Hostname()
		in.PCName = prompt("A name for this PC", core.SafeName(host))
	}
	session, _, err := app.SaveSetup(in)
	if err != nil {
		return err
	}
	fmt.Println()
	session.PrintOptions()
	fmt.Printf("\nSaved settings -> %s\nBackups are stored in %s\n", app.ConfigFile(), session.StorageLabel())
	if label := session.ExtraLabel(); label != "" {
		fmt.Printf("This PC also copies its backups to %s (keeping its newest %d there)\n", label, session.Cfg.Extra.Keep)
	}
	if count := session.SnapshotCount(); count > 0 {
		fmt.Printf("\nFound %d existing backup(s). Run 'sync' to bring them onto this PC.\n", count)
	} else {
		fmt.Println("\nNo backups yet. Run 'sync' (with the game closed) to make the first one.")
	}
	return nil
}

func selfTest(out io.Writer) bool { return checks.RunAll(out) }

func run(args []string) error {
	app := core.NewApp()
	app.AddonFS = addon.Files
	app.Ask = askConsole
	command := "gui"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	switch command {
	case "gui":
		fs := flag.NewFlagSet("gui", flag.ContinueOnError)
		port := fs.Int("port", 0, "port to use on this PC (0 picks a free one)")
		noWindow := fs.Bool("no-window", false, "print the address instead of opening a window")
		background := fs.Bool("background", false, "start without a window and look after the game (Windows starts it this way)")
		checkEvery := fs.Duration("check-every", 10*time.Minute, "how often to look for other PCs' backups in the background")
		resume := fs.Bool("resume", false, "take over from the version an update just replaced")
		if err := fs.Parse(args); err != nil {
			return nil
		}
		server := &ui.Server{App: app, Version: version, SelfTest: selfTest, KeepOpen: *noWindow,
			Background: *background, CheckEvery: *checkEvery, Resume: *resume}
		if api := os.Getenv("SYNCFOREVER_UPDATE_API"); api != "" {
			update.API = api // for testing the updater
		}
		if err := server.Run(*port, !*noWindow); err != nil {
			return err
		}
		return server.Restart()
	case "help", "-h", "--help", "/?":
		fmt.Printf(usage, version)
		return nil
	case "version", "--version":
		fmt.Println("SyncForever " + version)
		return nil
	case "setup":
		return setup(app, args)
	case "selftest":
		fmt.Println("Running the self-test in a temporary folder (your game and backups are not touched)...")
		fmt.Println()
		if !selfTest(os.Stdout) {
			return &core.SyncError{Msg: "The self-test FAILED on this PC. Don't sync with it until this is sorted out."}
		}
		fmt.Println("Self-test passed on this PC.")
		return nil
	}
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	var a core.Args
	switch command {
	case "sync", "play", "watch":
		fs.StringVar(&a.Prefer, "prefer", "", "cloud|local: which side wins if both changed (otherwise you are asked)")
		if command == "play" {
			fs.BoolVar(&a.NoLaunch, "no-launch", false, "don't start the game; wait for you to start it")
		}
	case "restore":
		fs.BoolVar(&a.Pick, "pick", false, "choose a backup instead of taking the newest")
		fs.StringVar(&a.Only, "only", "", "restore only these parts, e.g. --only addon-settings,sound")
		fs.StringVar(&a.Addons, "addons", "", "restore only these addons, e.g. --addons DBM,ElvUI (the others stay as they are)")
		fs.BoolVar(&a.DryRun, "dry-run", false, "only list what the restore would change; change nothing")
	}
	if err := fs.Parse(args); err != nil {
		return nil
	}
	rest := fs.Args()
	if a.Prefer != "" && a.Prefer != "cloud" && a.Prefer != "local" {
		return &core.SyncError{Msg: "Use --prefer cloud or --prefer local."}
	}
	switch command {
	case "set":
		if len(rest) != 2 {
			return &core.SyncError{Msg: "Use:  set <" + strings.Join(core.OptionNames, " | ") + "> on|off   or   set keep <number>   or   set keep-local <number>" +
				"   or   set account <your WoW account>|everyone   or   set main this|<PC name>|none   or   set addons-only <addon,addon,...>|all" +
				"   or   set backup-pace close|day|week   or   set backup-every sync|hour|day|week"}
		}
		a.Option, a.Value = rest[0], rest[1]
	case "keep":
		count := 0
		if len(rest) == 1 {
			count, _ = strconv.Atoi(rest[0])
		}
		if count < 1 {
			return &core.SyncError{Msg: "Use a number, e.g.  keep 14"}
		}
		a.Count = count
	default:
		if len(rest) > 0 {
			return &core.SyncError{Msg: "Didn't understand: " + strings.Join(rest, " ") + "\nRun 'help' to see the commands."}
		}
	}
	return app.Run(command, a)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}
