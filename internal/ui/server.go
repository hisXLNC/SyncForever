// Package ui is SyncForever's window: a page served only to this PC and shown in its own app window.
package ui

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hisXLNC/SyncForever/internal/core"
	"github.com/hisXLNC/SyncForever/internal/update"
)

//go:embed index.html
var page []byte

type question struct {
	ID      int           `json:"id"`
	Prompt  string        `json:"prompt"`
	Choices []core.Choice `json:"-"`
	Options []choiceJSON  `json:"choices"`
	reply   chan string
}

type choiceJSON struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

type statusJSON struct {
	Files        int             `json:"files"`
	Size         string          `json:"size"`
	Backups      int             `json:"backups"`
	LocalCopies  int             `json:"local_copies"` // this PC's own copies of its backups
	LocalKeep    int             `json:"local_keep"`
	Extra        string          `json:"extra"`  // where this PC also copies its backups, or ""
	Addons       []string        `json:"addons"` // the only addons synced; empty means all
	LatestPC     string          `json:"latest_pc"`
	LatestWhen   string          `json:"latest_when"`
	LatestAge    string          `json:"latest_age"`
	LocalChanged bool            `json:"local_changed"`
	CloudChanged bool            `json:"cloud_changed"`
	Storage      string          `json:"storage"`
	StorageName  string          `json:"storage_name"` // the place in a player's words, e.g. Google Drive
	ExtraName    string          `json:"extra_name"`
	PCName       string          `json:"pc_name"`
	WtfDir       string          `json:"wtf_dir"`
	AddonsDir    string          `json:"addons_dir"`
	Keep         int             `json:"keep"`
	Every        string          `json:"every"`       // how often a backup is kept: "", hour, day or week
	Pace         string          `json:"pace"`        // how often to back up by itself: "", day or week
	NextBackup   string          `json:"next_backup"` // when changes kept on this PC are next backed up
	StorageIsDir bool            `json:"storage_is_folder"`
	Switches     map[string]bool `json:"switches"`
	Account      string          `json:"account"` // the only WoW account synced, or "" for everyone's
	Main         string          `json:"main"`    // the PC the others take their settings from, or ""
	IsMain       bool            `json:"is_main"`
	PCs          []string        `json:"pcs"` // this PC and every PC with a backup
}

// Server runs the window.
type Server struct {
	App      *core.App
	Version  string
	SelfTest func(out io.Writer) bool // runs the built-in checks
	KeepOpen bool                     // don't exit when the window goes away (used when testing)
	// Background is set when Windows starts SyncForever at sign-in: no window, just the icon.
	// Elsewhere it turns on looking after the game without an icon (used when testing).
	Background bool
	CheckEvery time.Duration // how often to look for other PCs' backups while in the background
	Resume     bool          // take over from the version just replaced, on its address

	token string
	mu    sync.Mutex
	log   []string
	part  string // an unfinished line of output

	busy      bool
	busyLabel string
	waiting   bool // waiting for the game; can be stopped
	question  *question
	questions int
	status    *statusJSON
	problem   string    // why the status couldn't be worked out
	game      bool      // the game is running (or that can't be told)
	windows   int       // pages connected right now
	lastGone  time.Time // when the last page went away (or when the program started)
	done      chan struct{}
	quitOnce  sync.Once
	reopen    func()
	address   string

	tray         trayIcon
	sawGame      bool      // the game ran since the last look
	playHandles  bool      // Sync & Play is looking after this game session itself
	autoPending  bool      // a sync is wanted as soon as nothing else runs
	pendingLabel string    // what to call it
	lastCheck    time.Time // when other PCs' backups were last looked for
	lastOpened   time.Time // when a window was last opened from the icon

	update  *update.Release // a newer version that can be installed
	restart string          // after closing, start this program (the version just installed)
	port    int
}

func (s *Server) quit() { s.quitOnce.Do(func() { close(s.done) }) }

// Write collects what the sync logic prints, a line at a time.
func (s *Server) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	text := s.part + string(p)
	lines := strings.Split(text, "\n")
	s.part = lines[len(lines)-1]
	s.log = append(s.log, lines[:len(lines)-1]...)
	return len(p), nil
}

func (s *Server) say(format string, args ...any) { fmt.Fprintf(s, format+"\n", args...) }

func (s *Server) ask(prompt string, choices []core.Choice) (string, error) {
	q := &question{Prompt: prompt, Choices: choices, reply: make(chan string, 1)}
	for _, c := range choices {
		q.Options = append(q.Options, choiceJSON{c.Key, c.Label})
	}
	s.mu.Lock()
	s.questions++
	q.ID = s.questions
	s.question = q
	away := s.windows == 0
	reopen := s.reopen
	s.mu.Unlock()
	if away && reopen != nil {
		reopen() // the window was closed while waiting for the game; bring it back to ask
	}
	answer := <-q.reply
	s.mu.Lock()
	s.question = nil
	s.mu.Unlock()
	if answer == "" {
		return "", &core.SyncError{Msg: "Cancelled. Nothing was changed."}
	}
	return answer, nil
}

// start runs one piece of work in the background; only one runs at a time.
func (s *Server) start(label string, refresh bool, work func() error) bool {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return false
	}
	s.busy, s.busyLabel = true, label
	s.mu.Unlock()
	go func() {
		defer func() {
			if r := recover(); r != nil {
				s.say("Something went wrong inside SyncForever: %v", r)
			}
			s.mu.Lock()
			s.busy, s.busyLabel, s.waiting = false, "", false
			s.mu.Unlock()
		}()
		if work != nil {
			if err := work(); err != nil {
				s.say("%s", err.Error())
			}
		}
		if refresh {
			s.refreshStatus()
		}
	}()
	return true
}

func (s *Server) refreshStatus() {
	var out *statusJSON
	problem := ""
	if s.App.LoadConfig() != nil {
		session, err := s.App.OpenSession(false)
		if err == nil {
			var st core.Status
			if st, err = session.Status(); err == nil {
				out = &statusJSON{Files: st.Files, Size: core.HumanSize(st.Bytes), Backups: st.Backups,
					LatestPC: st.LatestPC, LocalCopies: st.LocalCopies, LocalKeep: st.LocalKeep, Extra: st.Extra, Addons: st.Addons, LocalChanged: st.LocalChanged, CloudChanged: st.CloudChanged,
					Storage: session.StorageLabel(), StorageName: session.StorageName(), ExtraName: session.ExtraName(), PCName: session.Cfg.PCName, WtfDir: session.WtfDir(),
					AddonsDir: session.AddonsDir(), Keep: session.Opt.Keep, Every: session.Opt.Every, Switches: map[string]bool{},
					StorageIsDir: session.Cfg.Storage != "webdav", Account: st.Account,
					Main: st.Main, IsMain: st.IsMain, PCs: st.PCs, Pace: st.Pace, NextBackup: st.NextBackup}
				for _, name := range core.OptionNames {
					out.Switches[name] = session.Opt.Get(name)
				}
				if st.LatestPC != "" {
					out.LatestWhen, out.LatestAge = core.ShortWhen(st.LatestTime, time.Now()), core.HumanAge(st.LatestTime)
				}
			}
		}
		if err != nil {
			problem = err.Error()
		}
	}
	s.mu.Lock()
	s.status, s.problem = out, problem
	s.mu.Unlock()
	s.updateTray()
}

func (s *Server) watchGame() {
	for {
		running := false
		if cfg := s.App.LoadConfig(); cfg != nil {
			running = s.App.GameRunning(cfg.WowDir)
		}
		s.mu.Lock()
		s.game = running
		s.mu.Unlock()
		s.lookAfterGame(running)
		s.updateTray()
		select {
		case <-s.done:
			return
		case <-time.After(3 * time.Second):
		}
	}
}

// watchWindow ends the program once the window is gone and nothing is in progress.
func (s *Server) watchWindow() {
	for {
		time.Sleep(time.Second)
		s.mu.Lock()
		quit := s.windows == 0 && time.Since(s.lastGone) > 6*time.Second && !s.busy && !s.KeepOpen
		s.mu.Unlock()
		if quit && !s.backgroundOn() {
			s.quit()
			return
		}
	}
}

// ---------------------------------------------------------------- the page's requests

func (s *Server) reply(w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(value)
}

func (s *Server) fail(w http.ResponseWriter, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": message})
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	from := 0
	fmt.Sscanf(r.URL.Query().Get("from"), "%d", &from)
	s.mu.Lock()
	defer s.mu.Unlock()
	if from < 0 || from > len(s.log) {
		from = 0
	}
	s.reply(w, map[string]any{
		"version": s.Version, "configured": s.App.LoadConfig() != nil, "busy": s.busy, "busy_label": s.busyLabel,
		"waiting": s.waiting, "game": s.game, "question": s.question, "status": s.status, "problem": s.problem,
		"log": append([]string{}, s.log[from:]...), "log_next": len(s.log),
		"background": map[string]bool{"supported": backgroundSupported(), "on": s.backgroundOn()},
		"update":     s.updateInfo(),
	})
}

func (s *Server) run(command string, args core.Args) func() error {
	return func() error { return s.App.Run(command, args) }
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name, Option, Value, Path, Addons string
		Dry                               bool
	}
	json.NewDecoder(r.Body).Decode(&in)
	started := true
	switch in.Name {
	case "sync":
		started = s.start("Syncing...", true, s.run("sync", core.Args{}))
	case "play", "watch":
		label := "Syncing, then starting the game..."
		if in.Name == "watch" {
			label = "Waiting for the game to close..."
		}
		started = s.start(label, true, func() error {
			s.mu.Lock()
			s.waiting = true
			s.mu.Unlock()
			return s.App.Run(in.Name, core.Args{})
		})
	case "stop":
		s.App.CancelWait()
	case "update":
		started = s.installUpdate()
	case "checkupdate":
		started = s.start("Checking for updates...", false, s.checkUpdatesNow)
	case "background":
		if !backgroundSupported() {
			s.fail(w, 400, "Running in the background is only available on Windows so far.")
			return
		}
		s.setBackground(in.Value == "on")
	case "open":
		// Only ever this PC's own game folder or backups folder, never a path from the page.
		cfg := s.App.LoadConfig()
		if cfg == nil {
			s.fail(w, 400, "Set up this PC first.")
			return
		}
		folder := cfg.WowDir
		if in.Option == "backups" {
			if cfg.Storage == "webdav" {
				s.fail(w, 400, "Your backups are on your NAS; open them there.")
				return
			}
			folder = filepath.Join(cfg.CloudDir, core.CloudSubdir)
		}
		if info, err := os.Stat(folder); err != nil || !info.IsDir() {
			s.fail(w, 400, "That folder isn't there: "+folder)
			return
		}
		OpenFolder(folder)
	case "refresh":
		started = s.start("Checking...", true, nil)
	case "set":
		started = s.start("Saving...", true, s.run("set", core.Args{Option: in.Option, Value: in.Value}))
	case "restore":
		label := "Restoring..."
		if in.Dry {
			label = "Checking what a restore would change..."
		}
		started = s.start(label, true, func() error {
			session, err := s.App.OpenSession(true)
			if err != nil {
				return err
			}
			if in.Value != "" {
				session.Only = strings.Split(in.Value, ",")
			}
			if in.Addons != "" {
				session.OnlyAddons = strings.Split(in.Addons, ",")
			}
			session.DryRun = in.Dry
			err = session.RestoreFrom(in.Path)
			if closeErr := session.Close(); err == nil {
				err = closeErr
			}
			return err
		})
	case "selftest":
		started = s.start("Checking this PC...", false, func() error {
			s.say("Running the self-test in a temporary folder (your game and backups are not touched)...")
			if s.SelfTest == nil || !s.SelfTest(s) {
				return &core.SyncError{Msg: "The self-test FAILED on this PC. Don't sync with it until this is sorted out."}
			}
			s.say("Self-test passed on this PC.")
			return nil
		})
	default:
		s.fail(w, 400, "Unknown action.")
		return
	}
	if !started {
		s.fail(w, 409, "SyncForever is busy. Wait for it to finish.")
		return
	}
	s.reply(w, map[string]bool{"ok": true})
}

func (s *Server) handleAnswer(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID  int
		Key string
	}
	json.NewDecoder(r.Body).Decode(&in)
	s.mu.Lock()
	q := s.question
	s.mu.Unlock()
	if q == nil || q.ID != in.ID {
		s.fail(w, 409, "That question is no longer open.")
		return
	}
	valid := in.Key == ""
	for _, c := range q.Choices {
		valid = valid || c.Key == in.Key
	}
	if !valid {
		s.fail(w, 400, "That isn't one of the choices.")
		return
	}
	select {
	case q.reply <- in.Key:
	default:
	}
	s.reply(w, map[string]bool{"ok": true})
}

func (s *Server) handleBackups(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		s.fail(w, 409, "SyncForever is busy. Wait for it to finish.")
		return
	}
	s.busy, s.busyLabel = true, "Looking for backups..."
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy, s.busyLabel = false, ""
		s.mu.Unlock()
	}()
	session, err := s.App.OpenSession(true)
	if err != nil {
		s.fail(w, 400, err.Error())
		return
	}
	list, err := session.RestoreChoices()
	if err != nil {
		s.fail(w, 400, err.Error())
		return
	}
	if list == nil {
		list = []core.BackupInfo{}
	}
	nameTimes(list, time.Now())
	s.reply(w, map[string]any{"backups": list, "into": session.WtfDir(), "storage": session.StorageLabel(), "storage_name": session.StorageName()})
}

// nameTimes words each backup's time the way Home does ("Today, 21:58"), adding the seconds
// only where two backups were made in the same minute, so each one can still be told apart.
func nameTimes(list []core.BackupInfo, now time.Time) {
	seen := map[string]int{}
	for _, b := range list {
		seen[core.ShortWhen(b.Time, now)]++
	}
	for i, b := range list {
		list[i].When = core.ShortWhen(b.Time, now)
		if seen[list[i].When] > 1 {
			list[i].When += time.Unix(b.Time, 0).In(now.Location()).Format(":05")
		}
	}
}

// handleAddons lists the addons on this PC, grouped with their modules, and the ones chosen.
func (s *Server) handleAddons(w http.ResponseWriter, r *http.Request) {
	session, err := s.App.OpenSession(false)
	if err != nil {
		s.fail(w, 400, err.Error())
		return
	}
	chosen := session.Opt.Addons
	if chosen == nil {
		chosen = []string{}
	}
	s.reply(w, map[string]any{"families": core.AddonFamilies(session.AddonNames()), "chosen": chosen})
}

// handleCompare says what restoring a backup would change on this PC, without changing anything.
func (s *Server) handleCompare(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		s.fail(w, 409, "SyncForever is busy. Wait for it to finish.")
		return
	}
	s.busy, s.busyLabel = true, "Comparing..."
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy, s.busyLabel = false, ""
		s.mu.Unlock()
	}()
	session, err := s.App.OpenSession(true)
	if err != nil {
		s.fail(w, 400, err.Error())
		return
	}
	diff, err := session.CompareWith(r.URL.Query().Get("path"))
	if err != nil {
		s.fail(w, 400, err.Error())
		return
	}
	s.reply(w, diff)
}

type settingsJSON struct {
	Wow         string   `json:"wow"`
	WtfDir      string   `json:"wtf_dir"`
	AddonsDir   string   `json:"addons_dir"`
	PCName      string   `json:"pc_name"`
	Storage     string   `json:"storage"`
	Cloud       string   `json:"cloud"`
	URL         string   `json:"url"`
	User        string   `json:"user"`
	Password    string   `json:"password"`
	HasPassword bool     `json:"has_password"`
	PinnedCert  string   `json:"pinned_cert"`
	Trusted     bool     `json:"trusted"`
	FoundWow    []string `json:"found_wow"`
	FoundCloud  []string `json:"found_cloud"`
	Configured  bool     `json:"configured"`
	Account     string   `json:"account"`  // sync only this WoW account; "" for everyone's
	Accounts    []string `json:"accounts"` // the accounts with settings in the game folder, newest first

	// A second place this PC also copies its backups to: "none", "folder" or "webdav".
	Extra            string `json:"extra"`
	ExtraDir         string `json:"extra_dir"`
	ExtraURL         string `json:"extra_url"`
	ExtraUser        string `json:"extra_user"`
	ExtraPassword    string `json:"extra_password"`
	ExtraHasPassword bool   `json:"extra_has_password"`
	ExtraPinnedCert  string `json:"extra_pinned_cert"`
	ExtraTrusted     bool   `json:"extra_trusted"`
	ExtraKeep        int    `json:"extra_keep"`
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	old := s.App.LoadConfig()
	if r.Method == http.MethodGet {
		out := settingsJSON{Storage: "folder", FoundWow: s.App.DetectWowDirs(), FoundCloud: s.App.DetectCloudDirs(),
			Extra: "none", ExtraKeep: core.DefaultKeep}
		out.PCName, _ = os.Hostname()
		out.PCName = core.SafeName(out.PCName)
		if old != nil {
			out.Configured = true
			out.Wow, out.WtfDir, out.AddonsDir, out.PCName, out.Storage = old.WowDir, old.WtfDir, old.AddonsDir, old.PCName, old.Storage
			out.Account = old.Account
			if p := old.Extra; p != nil {
				out.Extra, out.ExtraKeep = p.Storage, p.Keep
				if p.Storage == "webdav" && p.WebDAV != nil {
					out.ExtraURL, out.ExtraUser, out.ExtraHasPassword = p.WebDAV.URL, p.WebDAV.User, p.WebDAV.Password != ""
					out.ExtraTrusted = p.WebDAV.PinnedCert != ""
				} else {
					out.ExtraDir = p.Dir
				}
			}
			if old.Storage == "webdav" && old.WebDAV != nil {
				out.URL, out.User, out.HasPassword = old.WebDAV.URL, old.WebDAV.User, old.WebDAV.Password != ""
				out.Trusted = old.WebDAV.PinnedCert != ""
			} else {
				out.Cloud = old.CloudDir
			}
		} else {
			if len(out.FoundWow) > 0 {
				out.Wow = out.FoundWow[0]
			}
			if len(out.FoundCloud) > 0 {
				out.Cloud = out.FoundCloud[0]
			}
		}
		wtf := out.WtfDir
		if wtf == "" && out.Wow != "" {
			wtf = filepath.Join(out.Wow, "WTF")
		}
		out.Accounts = core.AccountsIn(wtf)
		if out.Accounts == nil {
			out.Accounts = []string{}
		}
		s.reply(w, out)
		return
	}
	var in settingsJSON
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		s.fail(w, 400, "Couldn't read the settings.")
		return
	}
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		s.fail(w, 409, "SyncForever is busy. Wait for it to finish.")
		return
	}
	s.busy, s.busyLabel = true, "Saving settings..."
	s.mu.Unlock()
	setup := core.Setup{Wow: in.Wow, Cloud: in.Cloud, PCName: in.PCName, Storage: in.Storage,
		WtfDir: in.WtfDir, AddonsDir: in.AddonsDir, Account: in.Account}
	if in.Storage == "webdav" {
		dav := &core.WebDAV{URL: in.URL, User: in.User, Password: in.Password, PinnedCert: in.PinnedCert}
		if old != nil && old.WebDAV != nil && strings.TrimRight(strings.TrimSpace(in.URL), "/") == old.WebDAV.URL {
			if dav.Password == "" && in.User == old.WebDAV.User {
				dav.Password = old.WebDAV.Password // left blank means unchanged
			}
			if dav.PinnedCert == "" {
				dav.PinnedCert = old.WebDAV.PinnedCert
			}
		}
		setup.WebDAV = dav
	}
	if in.Extra != "" { // a page that doesn't know about a second place leaves it as it is
		setup.Extra = &core.Place{Storage: in.Extra, Dir: in.ExtraDir, Keep: in.ExtraKeep}
	}
	if in.Extra == "webdav" {
		dav := &core.WebDAV{URL: in.ExtraURL, User: in.ExtraUser, Password: in.ExtraPassword, PinnedCert: in.ExtraPinnedCert}
		if old != nil && old.Extra != nil && old.Extra.WebDAV != nil && strings.TrimRight(strings.TrimSpace(in.ExtraURL), "/") == old.Extra.WebDAV.URL {
			if dav.Password == "" && in.ExtraUser == old.Extra.WebDAV.User {
				dav.Password = old.Extra.WebDAV.Password // left blank means unchanged
			}
			if dav.PinnedCert == "" {
				dav.PinnedCert = old.Extra.WebDAV.PinnedCert
			}
		}
		setup.Extra.WebDAV = dav
	}
	session, first, err := s.App.SaveSetup(setup)
	s.mu.Lock()
	s.busy, s.busyLabel = false, ""
	s.mu.Unlock()
	if err != nil {
		s.fail(w, 400, err.Error())
		return
	}
	s.say("Settings saved. Backups are stored in %s", session.StorageLabel())
	if label := session.ExtraLabel(); label != "" {
		s.say("This PC also copies its backups to %s", label)
	}
	if count := session.SnapshotCount(); count > 0 {
		s.say("Found %d existing backup(s). Press Sync now to bring them onto this PC.", count)
	} else if first {
		s.say("No backups yet. Press Sync now (with the game closed) to make the first one.")
	}
	s.start("Checking...", true, nil)
	s.reply(w, map[string]bool{"ok": true})
}

func (s *Server) handleTrust(w http.ResponseWriter, r *http.Request) {
	var in struct{ URL string }
	json.NewDecoder(r.Body).Decode(&in)
	pem, fingerprint, err := core.FetchCertificate(in.URL)
	if err != nil {
		s.fail(w, 400, err.Error())
		return
	}
	s.reply(w, map[string]string{"pinned_cert": pem, "fingerprint": fingerprint})
}

// handleBrowse lists the folders inside a folder, for choosing one.
func (s *Server) handleBrowse(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	type item struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	out := struct {
		Path   string `json:"path"`
		Parent string `json:"parent"`
		Top    bool   `json:"top"`
		Items  []item `json:"items"`
		Places []item `json:"places"`
		Game   bool   `json:"game"`
	}{Items: []item{}, Places: []item{}}
	home, _ := os.UserHomeDir()
	if home != "" {
		out.Places = append(out.Places, item{"Home", home})
		for _, name := range []string{"Desktop", "Documents"} {
			if info, err := os.Stat(filepath.Join(home, name)); err == nil && info.IsDir() {
				out.Places = append(out.Places, item{name, filepath.Join(home, name)})
			}
		}
	}
	var drives []item
	if s.App.Windows {
		for _, letter := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ" {
			root := string(letter) + `:\`
			if _, err := os.Stat(root); err == nil {
				drives = append(drives, item{root, root})
			}
		}
		out.Places = append(out.Places, drives...)
	}
	for path != "" {
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			break
		}
		parent := filepath.Dir(path)
		if parent == path {
			path = ""
			break
		}
		path = parent // start from the nearest folder that exists
	}
	if path == "" {
		if s.App.Windows {
			out.Top, out.Items = true, drives
			s.reply(w, out)
			return
		}
		path = home
		if path == "" {
			path = "/"
		}
	}
	path = filepath.Clean(path)
	out.Path = path
	if parent := filepath.Dir(path); parent != path {
		out.Parent = parent
	}
	out.Game = core.LooksLikeGameFolder(path)
	entries, _ := os.ReadDir(path)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") || strings.HasPrefix(entry.Name(), "$") {
			continue
		}
		full := filepath.Join(path, entry.Name())
		if info, err := os.Stat(full); err == nil && info.IsDir() {
			out.Items = append(out.Items, item{entry.Name(), full})
		}
	}
	sort.Slice(out.Items, func(i, j int) bool { return strings.ToLower(out.Items[i].Name) < strings.ToLower(out.Items[j].Name) })
	s.reply(w, out)
}

// handleAlive is a connection the page keeps open for as long as it exists, which is how
// the program knows its window has been closed.
func (s *Server) handleAlive(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.fail(w, 500, "Not supported.")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	s.mu.Lock()
	s.windows++
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.windows--
		s.lastGone = time.Now()
		last := s.windows == 0
		s.mu.Unlock()
		if last && s.backgroundOn() {
			go s.tellAboutTray()
		}
	}()
	for {
		if _, err := io.WriteString(w, ": here\n\n"); err != nil {
			return
		}
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-s.done:
			return
		case <-time.After(15 * time.Second):
		}
	}
}

// guard lets through only requests from this program's own page.
func (s *Server) guard(host string, next http.HandlerFunc, methods ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		allowed := false
		for _, m := range methods {
			allowed = allowed || r.Method == m
		}
		token := r.Header.Get("X-SyncForever")
		if token == "" {
			token = r.URL.Query().Get("t")
		}
		origin := r.Header.Get("Origin")
		if r.Host != host || token != s.token || !allowed || (origin != "" && origin != "http://"+host) {
			s.fail(w, 403, "Not allowed.")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next(w, r)
	}
}

type instance struct {
	Port  int    `json:"port"`
	Token string `json:"token"`
}

func (s *Server) instanceFile() string { return filepath.Join(s.App.Home, "window.json") }

// alreadyOpen returns the address of a SyncForever window that is already running, if any.
func (s *Server) alreadyOpen() string {
	data, err := os.ReadFile(s.instanceFile())
	var other instance
	if err != nil || json.Unmarshal(data, &other) != nil || other.Port == 0 {
		return ""
	}
	address := fmt.Sprintf("http://127.0.0.1:%d/?t=%s", other.Port, other.Token)
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/api/ping?t=%s", other.Port, other.Token))
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 100))
	if resp.StatusCode != 200 || !strings.Contains(string(body), "syncforever") {
		return ""
	}
	return address
}

// Run shows the window and returns when it has been closed and nothing is in progress.
// With show false it only prints the address (for testing).
func (s *Server) Run(port int, show bool) error {
	if exe, err := os.Executable(); err == nil {
		go update.Cleanup(exe) // the copy an update left behind
	}
	if s.Resume {
		show = false // the window is already open and reconnects by itself
	} else if show || s.Background {
		if address := s.alreadyOpen(); address != "" {
			if !s.Background && !focusWindow() {
				OpenWindow(address)
			}
			return nil // already running; at sign-in there is nothing more to do
		}
	}
	if s.Background && !s.backgroundOn() {
		setStartup(false) // switched off since; Windows shouldn't start it again
		return nil
	}
	if s.CheckEvery <= 0 {
		s.CheckEvery = 10 * time.Minute
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	s.token = hex.EncodeToString(raw)
	if token := os.Getenv(resumeTokenVariable); s.Resume && token != "" {
		s.token = token
		os.Unsetenv(resumeTokenVariable)
	}
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	for tries := 0; err != nil && s.Resume && tries < 30; tries++ {
		time.Sleep(500 * time.Millisecond) // the previous version may still be letting go of it
		listener, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	}
	if err != nil {
		return fmt.Errorf("couldn't open the window (%v)", err)
	}
	defer listener.Close()
	s.port = listener.Addr().(*net.TCPAddr).Port
	host := listener.Addr().String()
	address := "http://" + host + "/?t=" + s.token
	s.done = make(chan struct{})
	s.address = address
	s.lastGone = time.Now().Add(2 * time.Minute) // time for the window to appear
	s.lastCheck = time.Now()
	if s.Background {
		// Just signed in to Windows: catch up on what other PCs did, and on any game played
		// while SyncForever wasn't running.
		s.autoPending, s.pendingLabel = true, "Syncing..."
	}
	s.App.Out = s
	s.App.Ask = s.ask
	if show || s.Background {
		s.reopen = func() { OpenWindow(address) }
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.guard(host, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src data:")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Write(page)
	}, "GET"))
	mux.HandleFunc("/api/ping", s.guard(host, func(w http.ResponseWriter, r *http.Request) {
		s.reply(w, map[string]string{"app": "syncforever"})
	}, "GET"))
	mux.HandleFunc("/api/state", s.guard(host, s.handleState, "GET"))
	mux.HandleFunc("/api/action", s.guard(host, s.handleAction, "POST"))
	mux.HandleFunc("/api/answer", s.guard(host, s.handleAnswer, "POST"))
	mux.HandleFunc("/api/backups", s.guard(host, s.handleBackups, "GET"))
	mux.HandleFunc("/api/addons", s.guard(host, s.handleAddons, "GET"))
	mux.HandleFunc("/api/compare", s.guard(host, s.handleCompare, "GET"))
	mux.HandleFunc("/api/settings", s.guard(host, s.handleSettings, "GET", "POST"))
	mux.HandleFunc("/api/locate", s.guard(host, func(w http.ResponseWriter, r *http.Request) {
		wow, cloud := s.App.DetectWowDirs(), s.App.DetectCloudDirs()
		if wow == nil {
			wow = []string{}
		}
		if cloud == nil {
			cloud = []string{}
		}
		s.reply(w, map[string][]string{"found_wow": wow, "found_cloud": cloud})
	}, "GET"))
	mux.HandleFunc("/api/trust", s.guard(host, s.handleTrust, "POST"))
	mux.HandleFunc("/api/browse", s.guard(host, s.handleBrowse, "GET"))
	mux.HandleFunc("/api/alive", s.guard(host, s.handleAlive, "GET"))

	if data, err := json.Marshal(instance{listener.Addr().(*net.TCPAddr).Port, s.token}); err == nil {
		os.MkdirAll(s.App.Home, 0o755)
		os.WriteFile(s.instanceFile(), data, 0o600)
		defer os.Remove(s.instanceFile())
	}
	go http.Serve(listener, mux)
	if s.backgroundOn() {
		if err := setStartup(true); err != nil { // also follows the program if it was moved
			s.say("Couldn't set SyncForever to start with Windows (%v).", err)
		}
		s.showTray()
	}
	go s.watchGame()
	go s.watchWindow()
	go s.watchUpdates()
	if s.Resume {
		s.say("Updated to SyncForever %s.", s.Version)
	}
	s.start("Checking...", true, nil)
	if show && !s.Background {
		OpenWindow(address)
	} else if !s.Resume {
		fmt.Println(address)
	}
	<-s.done
	s.mu.Lock()
	tray := s.tray
	s.tray = nil
	s.mu.Unlock()
	if tray != nil {
		tray.Close()
	}
	return nil
}

func (s *Server) updateInfo() *updateJSON {
	if s.update == nil {
		return nil
	}
	return &updateJSON{Version: s.update.Version, Page: s.update.Page}
}
