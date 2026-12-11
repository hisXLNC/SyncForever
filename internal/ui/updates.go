package ui

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/hisXLNC/SyncForever/internal/core"
	"github.com/hisXLNC/SyncForever/internal/update"
)

// Updates: SyncForever looks for a newer version now and then. With its window open it offers
// the update with a button; running only by the clock, it updates itself while the game is
// closed. Either way the new version takes over at once, in the same window.

const resumeTokenVariable = "SYNCFOREVER_RESUME_TOKEN"

type updateJSON struct {
	Version string `json:"version"`
	Page    string `json:"page"`
}

func (s *Server) checkForUpdate() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	found, err := update.Check(s.Version, exe)
	if err != nil || found == nil {
		return
	}
	s.mu.Lock()
	known := s.update != nil && s.update.Version == found.Version
	s.update = found
	tray := s.tray
	s.mu.Unlock()
	if known {
		return
	}
	s.say("SyncForever %s is available (you have %s).", found.Version, s.Version)
	if tray != nil && s.windowsOpen() > 0 {
		tray.Notify("SyncForever "+found.Version+" is available", "Open SyncForever and press Update.", false)
	}
}

// checkUpdatesNow looks for a newer version because the player asked in the window, and says
// what it found.
func (s *Server) checkUpdatesNow() error {
	message, _, err := s.lookForUpdates()
	if err != nil {
		return err
	}
	s.say("%s", message)
	return nil
}

// checkUpdatesFromIcon is the same, asked from the icon by the clock: the answer pops up there.
func (s *Server) checkUpdatesFromIcon() {
	message, found, err := s.lookForUpdates()
	s.mu.Lock()
	tray := s.tray
	s.mu.Unlock()
	if err != nil {
		message = err.Error()
	} else {
		s.say("%s", message)
	}
	if tray == nil {
		return
	}
	switch {
	case err != nil:
		tray.Notify("Couldn't check for updates", message, true)
	case found:
		tray.Notify("A new SyncForever is available", "Click here to open SyncForever, then press Update now.", false)
	default:
		tray.Notify("SyncForever", message, false)
	}
}

// lookForUpdates checks GitHub for a newer version and words the answer for the player.
func (s *Server) lookForUpdates() (message string, found bool, err error) {
	if !update.Numbered(s.Version) {
		return fmt.Sprintf("This is a test build (%s), so it doesn't update itself. Releases are at %s", s.Version, releasesPage), false, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return "", false, err
	}
	release, pending, err := update.CheckAll(s.Version, exe)
	if err != nil {
		return "", false, &core.SyncError{Msg: "Couldn't check for updates (" + err.Error() + "). Check the internet connection and try again."}
	}
	s.mu.Lock()
	s.update = release
	s.mu.Unlock()
	switch {
	case release != nil && pending != "":
		return fmt.Sprintf("SyncForever %s is available (you have %s). Press Update now at the top to install it. %s is on its way too.",
			release.Version, s.Version, pending), true, nil
	case release != nil:
		return fmt.Sprintf("SyncForever %s is available (you have %s). Press Update now at the top to install it.", release.Version, s.Version), true, nil
	case pending != "":
		return fmt.Sprintf("SyncForever %s is on its way: GitHub is still preparing the download. Check again in a few minutes.", pending), false, nil
	}
	return fmt.Sprintf("You have the newest version, %s.", s.Version), false, nil
}

// releasesPage lists every version, for downloading one by hand.
const releasesPage = "https://github.com/hisXLNC/SyncForever/releases"

func (s *Server) windowsOpen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.windows
}

// watchUpdates looks for a new version soon after starting and then a few times a day. With no
// window open and the game closed it installs it straight away.
func (s *Server) watchUpdates() {
	if os.Getenv("SYNCFOREVER_NO_UPDATES") != "" {
		return
	}
	wait := 20 * time.Second
	for {
		select {
		case <-s.done:
			return
		case <-time.After(wait):
		}
		wait = 6 * time.Hour
		s.checkForUpdate()
		s.mu.Lock()
		quiet := s.update != nil && s.windows == 0 && !s.game && !s.busy && s.backgroundOn()
		s.mu.Unlock()
		if quiet {
			s.installUpdate()
		}
	}
}

// installUpdate puts the new version in place and hands over to it.
func (s *Server) installUpdate() bool {
	s.mu.Lock()
	found := s.update
	s.mu.Unlock()
	if found == nil {
		return false
	}
	return s.start("Updating to "+found.Version+"...", false, func() error {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		s.say("Downloading SyncForever %s...", found.Version)
		if err := update.Install(found, exe); err != nil {
			s.say("The update didn't work: %v. You can download it from %s", err, found.Page)
			return nil
		}
		s.say("Updated to %s. Restarting SyncForever...", found.Version)
		s.mu.Lock()
		tray := s.tray
		s.restart = exe
		s.mu.Unlock()
		if tray != nil && s.windowsOpen() == 0 {
			tray.Notify("SyncForever updated", "Now on "+found.Version+".", false)
		}
		time.Sleep(time.Second) // let an open window see the message
		s.quit()
		return nil
	})
}

// Restart starts the program that Run was told to hand over to, if any, on the same address
// so an open window carries on. It is called after Run returns.
func (s *Server) Restart() error {
	if s.restart == "" {
		return nil
	}
	args := []string{"gui", "--resume", "--port", strconv.Itoa(s.port)}
	if s.Background {
		args = append(args, "--background")
	}
	cmd := exec.Command(s.restart, args...)
	cmd.Env = append(os.Environ(), resumeTokenVariable+"="+s.token)
	return cmd.Start()
}
