//go:build !windows

package ui

import "errors"

// The icon by the clock and starting at sign-in are only made for Windows so far.
func backgroundSupported() bool { return false }

func startTray(string, func(), func(), func(), func()) (trayIcon, error) {
	return nil, errors.New("not available on this system")
}

func setStartup(bool) error { return nil }

func startupEntry() string { return "" }

func screenHeight() int { return 0 }

func focusWindow() bool { return false }
