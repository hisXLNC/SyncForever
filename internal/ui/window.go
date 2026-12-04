package ui

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

func firstExisting(paths ...string) string {
	for _, path := range paths {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

func launch(name string, args ...string) bool {
	cmd := exec.Command(name, args...)
	if cmd.Start() != nil {
		return false
	}
	go cmd.Wait()
	return true
}

// OpenFolder shows a folder in the system's file manager.
func OpenFolder(folder string) {
	switch runtime.GOOS {
	case "windows":
		launch("explorer", folder)
	case "darwin":
		launch("open", folder)
	default:
		launch("xdg-open", folder)
	}
}

// OpenWindow shows the page in a window of its own where a suitable browser is installed
// (Edge is part of Windows), and otherwise in the default browser.
func OpenWindow(address string) {
	height := 600
	if screen := screenHeight(); screen > 0 && screen-16 < height {
		height = max(screen-16, 480) // never taller than the screen
	}
	app := []string{"--app=" + address, fmt.Sprintf("--window-size=680,%d", height)}
	switch runtime.GOOS {
	case "windows":
		var candidates []string
		for _, base := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
			if base != "" {
				candidates = append(candidates, filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"),
					filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"),
					filepath.Join(base, "BraveSoftware", "Brave-Browser", "Application", "brave.exe"))
			}
		}
		if browser := firstExisting(candidates...); browser != "" && launch(browser, app...) {
			return
		}
		launch("rundll32", "url.dll,FileProtocolHandler", address)
	case "darwin":
		for _, name := range []string{"Google Chrome", "Microsoft Edge", "Brave Browser", "Chromium"} {
			if _, err := os.Stat("/Applications/" + name + ".app"); err == nil {
				if launch("open", append([]string{"-na", name, "--args"}, app...)...) {
					return
				}
			}
		}
		launch("open", address)
	default:
		for _, name := range []string{"chromium", "chromium-browser", "google-chrome", "google-chrome-stable", "microsoft-edge", "brave-browser"} {
			if path, err := exec.LookPath(name); err == nil && launch(path, app...) {
				return
			}
		}
		launch("xdg-open", address)
	}
}
