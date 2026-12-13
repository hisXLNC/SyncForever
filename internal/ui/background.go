package ui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// Running in the background: SyncForever stays by the clock after its window closes, starts
// when Windows does, brings in other PCs' settings while the game is closed, and backs up as
// soon as the game closes, however the game was started.

// trayIcon is the icon by the clock.
type trayIcon interface {
	SetStatus(text string)
	Notify(title, text string, warning bool)
	Close()
}

type prefs struct {
	Background *bool `json:"background,omitempty"` // unset means on
	ToldTray   bool  `json:"told_tray,omitempty"`  // the player was told it keeps running by the clock
}

func (s *Server) prefsFile() string { return filepath.Join(s.App.Home, "prefs.json") }

func (s *Server) loadPrefs() prefs {
	var p prefs
	if data, err := os.ReadFile(s.prefsFile()); err == nil {
		json.Unmarshal(data, &p)
	}
	return p
}

func (s *Server) savePrefs(p prefs) {
	data, _ := json.Marshal(p)
	os.MkdirAll(s.App.Home, 0o755)
	os.WriteFile(s.prefsFile(), data, 0o644)
}

// backgroundOn says whether SyncForever looks after the game by itself. Where it is supported
// (Windows) that is the player's choice, on unless switched off. Elsewhere it is only on when
// started with --background, which the tests use.
func (s *Server) backgroundOn() bool {
	if !backgroundSupported() {
		return s.Background
	}
	p := s.loadPrefs()
	return p.Background == nil || *p.Background
}

// setBackground switches running in the background on or off.
func (s *Server) setBackground(on bool) error {
	p := s.loadPrefs()
	p.Background = &on
	s.savePrefs(p)
	if err := setStartup(on); err != nil {
		s.say("Couldn't change whether SyncForever starts with Windows (%v).", err)
	}
	if on {
		s.say("SyncForever now runs in the background: it starts with Windows and backs up whenever the game closes.")
		s.mu.Lock()
		s.autoPending = true // catch up now
		s.mu.Unlock()
		s.showTray()
	} else {
		s.say("SyncForever no longer runs in the background. Use Sync now, or Sync & Play, to sync.")
		s.mu.Lock()
		tray := s.tray
		s.tray = nil
		s.mu.Unlock()
		if tray != nil {
			tray.Close()
		}
	}
	return nil
}

// showTray puts the icon by the clock, if it isn't there yet.
func (s *Server) showTray() {
	if !backgroundSupported() {
		return
	}
	s.mu.Lock()
	have := s.tray != nil
	s.mu.Unlock()
	if have {
		return
	}
	tray, err := startTray(s.trayStatus(), s.openWindow, func() {
		s.autoSync("Syncing...", false) // the player chose Sync from the icon: back up straight away
	}, s.checkUpdatesFromIcon, s.quit)
	if err != nil {
		s.say("Couldn't put SyncForever's icon by the clock (%v). It still backs up when the game closes.", err)
		return
	}
	s.mu.Lock()
	s.tray = tray
	s.mu.Unlock()
}

// openWindow shows SyncForever's window: the one already open if there is one, else a new one.
// Clicks in quick succession (a double-click, or impatience while it loads) open only one.
func (s *Server) openWindow() {
	s.mu.Lock()
	address := s.address
	tooSoon := time.Since(s.lastOpened) < 4*time.Second
	if !tooSoon {
		s.lastOpened = time.Now()
	}
	s.mu.Unlock()
	if focusWindow() || tooSoon || address == "" {
		return
	}
	OpenWindow(address)
}

// trayStatus is a few words about how things stand, for the icon.
func (s *Server) trayStatus() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case s.question != nil:
		return "waiting for your choice"
	case s.busy && s.busyLabel != "":
		return strings.TrimSuffix(s.busyLabel, "...")
	case s.App.LoadConfig() == nil:
		return "not set up yet"
	case s.game:
		return "the game is running"
	case s.problem != "":
		return "needs a look"
	case s.status != nil && s.status.Main != "" && !s.status.IsMain && !s.status.CloudChanged:
		return "in step with " + s.status.Main // a PC that follows the main PC never uploads
	case s.status != nil && s.status.NextBackup != "" && !s.status.CloudChanged:
		return "changes kept here, backed up " + s.status.NextBackup
	case s.status != nil && (s.status.LocalChanged || s.status.CloudChanged):
		return "changes waiting to sync"
	case s.status != nil:
		return "everything is in sync"
	}
	return "starting"
}

func (s *Server) updateTray() {
	s.mu.Lock()
	tray := s.tray
	s.mu.Unlock()
	if tray != nil {
		tray.SetStatus(s.trayStatus())
	}
}

// autoSync starts a sync of its own accord and tells the player afterwards what came of it.
// It returns false when something else is running; then it is tried again later. With auto,
// it backs up only when a backup is due (how often to back up).
func (s *Server) autoSync(label string, auto bool) bool {
	s.mu.Lock()
	from := len(s.log)
	s.mu.Unlock()
	return s.start(label, true, func() error {
		err := s.App.Run("sync", core.Args{Auto: auto})
		s.notifyAfter(from, err)
		return err
	})
}

func (s *Server) notifyAfter(from int, err error) {
	s.mu.Lock()
	tray := s.tray
	lines := append([]string{}, s.log[min(from, len(s.log)):]...)
	s.mu.Unlock()
	if tray == nil {
		return
	}
	if err != nil {
		text := strings.SplitN(err.Error(), "\n", 2)[0]
		tray.Notify("SyncForever needs a look", text, true)
		return
	}
	for _, line := range lines {
		switch {
		case strings.HasPrefix(line, "Restored "):
			text := strings.TrimSuffix(line, ", each checked after copying.")
			tray.Notify("Settings updated", text+".", false)
			return
		case strings.HasPrefix(line, "Backed up "):
			tray.Notify("Settings backed up", "Your WoW settings are saved. Your other PCs get them at their next sync.", false)
			return
		}
	}
}

// lookAfterGame runs every few seconds while in the background: it notices the game closing,
// and while the game is closed it now and then brings in what other PCs backed up.
func (s *Server) lookAfterGame(running bool) {
	if !s.backgroundOn() || s.App.LoadConfig() == nil {
		return
	}
	s.mu.Lock()
	if running {
		s.sawGame = true
		s.playHandles = s.playHandles || s.waiting // Sync & Play backs up by itself
		s.mu.Unlock()
		return
	}
	if s.sawGame {
		s.sawGame = false
		if !s.playHandles {
			s.autoPending = true
			s.pendingLabel = "Game closed. Syncing..."
		}
		s.playHandles = false
	}
	pending, label := s.autoPending, s.pendingLabel
	due := time.Since(s.lastCheck) >= s.CheckEvery && !s.busy
	s.mu.Unlock()
	if pending {
		if label == "" {
			label = "Syncing..."
		}
		if s.autoSync(label, true) {
			s.mu.Lock()
			s.autoPending, s.pendingLabel = false, ""
			s.lastCheck = time.Now()
			s.mu.Unlock()
		}
		return
	}
	if !due {
		return
	}
	// Through start, like everything else, so it never overlaps other work.
	s.start("Checking for newer backups...", false, func() error {
		s.mu.Lock()
		s.lastCheck = time.Now()
		s.mu.Unlock()
		session, err := s.App.OpenSession(false)
		if err != nil {
			return nil // tried again next time; a cloud drive or NAS may just be offline
		}
		waiting := session.NewerBackupWaiting()
		session.Close()
		if !waiting {
			return nil
		}
		s.mu.Lock()
		s.busyLabel = "Getting your newest settings..."
		from := len(s.log)
		s.mu.Unlock()
		err = s.App.Run("sync", core.Args{Auto: true})
		s.notifyAfter(from, err)
		s.refreshStatus()
		return err
	})
}

// tellAboutTray mentions once that closing the window leaves SyncForever running by the clock.
func (s *Server) tellAboutTray() {
	s.mu.Lock()
	tray := s.tray
	s.mu.Unlock()
	if tray == nil {
		return
	}
	p := s.loadPrefs()
	if p.ToldTray {
		return
	}
	p.ToldTray = true
	s.savePrefs(p)
	tray.Notify("SyncForever is still running", "It keeps your settings backed up from here by the clock. "+
		"Right-click the icon to quit.", false)
}
