package ui

import (
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// The structures passed to Windows must have exactly the sizes Windows expects.
func TestWindowsStructureSizes(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("sizes checked for 64-bit Windows")
	}
	for name, got := range map[string]uintptr{
		"NOTIFYICONDATAW": unsafe.Sizeof(notifyIconData{}), "WNDCLASSEXW": unsafe.Sizeof(wndClassEx{}), "MSG": unsafe.Sizeof(msg{}),
	} {
		want := map[string]uintptr{"NOTIFYICONDATAW": 976, "WNDCLASSEXW": 80, "MSG": 48}[name]
		if got != want {
			t.Errorf("%s is %d bytes, Windows expects %d", name, got, want)
		}
	}
}

func TestStartingWithWindows(t *testing.T) {
	before := startupEntry()
	defer func() { // leave this PC as it was
		if before == "" {
			setStartup(false)
		} else if key, err := openRunKey(keySetValue); err == nil {
			name, _ := syscall.UTF16PtrFromString(runValue)
			setRunValue(key, name, before)
			procRegCloseKey.Call(key)
		}
	}()
	if err := setStartup(true); err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	entry := startupEntry()
	if !strings.Contains(entry, exe) || !strings.HasSuffix(entry, " gui --background") {
		t.Fatalf("Windows would start %q", entry)
	}
	if err := setStartup(false); err != nil {
		t.Fatal(err)
	}
	if entry := startupEntry(); entry != "" {
		t.Fatalf("still starts with Windows: %q", entry)
	}
	if err := setStartup(false); err != nil {
		t.Fatalf("switching off twice failed: %v", err)
	}
}

func TestTrayIcon(t *testing.T) {
	if loadTrayIcon() == 0 {
		t.Fatal("the icon couldn't be made from the embedded picture")
	}
	tray, err := startTray("testing", func() {}, func() {}, func() {}, func() {})
	if err != nil {
		t.Skipf("no taskbar to show the icon on here: %v", err)
	}
	tray.SetStatus("still testing")
	tray.Notify("SyncForever test", "This is only a test.", false)
	tray.Close()
}

func TestFocusWithoutAWindow(t *testing.T) {
	if focusWindow() {
		t.Skip("a SyncForever window happens to be open on this PC")
	}
}
