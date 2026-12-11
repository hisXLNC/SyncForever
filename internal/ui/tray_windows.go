package ui

import (
	"embed"
	"errors"
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

//go:embed icons/tray-*.png
var trayIcons embed.FS

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	procRegisterClassEx          = user32.NewProc("RegisterClassExW")
	procCreateWindowEx           = user32.NewProc("CreateWindowExW")
	procDefWindowProc            = user32.NewProc("DefWindowProcW")
	procDestroyWindow            = user32.NewProc("DestroyWindow")
	procGetMessage               = user32.NewProc("GetMessageW")
	procTranslateMessage         = user32.NewProc("TranslateMessage")
	procDispatchMessage          = user32.NewProc("DispatchMessageW")
	procPostMessage              = user32.NewProc("PostMessageW")
	procPostQuitMessage          = user32.NewProc("PostQuitMessage")
	procCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	procAppendMenu               = user32.NewProc("AppendMenuW")
	procSetMenuDefaultItem       = user32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	procDestroyMenu              = user32.NewProc("DestroyMenu")
	procSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	procGetCursorPos             = user32.NewProc("GetCursorPos")
	procRegisterWindowMessage    = user32.NewProc("RegisterWindowMessageW")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
	procFindWindow               = user32.NewProc("FindWindowW")
	procIsIconic                 = user32.NewProc("IsIconic")
	procShowWindow               = user32.NewProc("ShowWindow")
	procShellNotifyIcon          = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandle          = kernel32.NewProc("GetModuleHandleW")
	procRegCreateKeyEx           = advapi32.NewProc("RegCreateKeyExW")
	procRegSetValueEx            = advapi32.NewProc("RegSetValueExW")
	procRegDeleteValue           = advapi32.NewProc("RegDeleteValueW")
	procRegQueryValueEx          = advapi32.NewProc("RegQueryValueExW")
	procRegCloseKey              = advapi32.NewProc("RegCloseKey")
)

const (
	wmClose         = 0x0010
	wmCommand       = 0x0111
	wmNull          = 0x0000
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmUser          = 0x0400
	wmApp           = 0x8000
	wmTray          = wmApp + 1
	ninBalloonClick = wmUser + 5

	nimAdd      = 0
	nimModify   = 1
	nimDelete   = 2
	nifMessage  = 0x01
	nifIcon     = 0x02
	nifTip      = 0x04
	nifInfo     = 0x10
	niifInfo    = 0x01
	niifWarning = 0x02
	niifNoSound = 0x10

	mfString       = 0x0000
	mfGrayed       = 0x0001
	mfSeparator    = 0x0800
	tpmReturnCmd   = 0x0100
	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	smCxSmIcon     = 49

	menuOpen    = 1
	menuSync    = 2
	menuQuit    = 3
	menuUpdates = 4

	hkeyCurrentUser = 0x80000001
	keySetValue     = 0x0002
	keyQueryValue   = 0x0001
	regSZ           = 1
	runKey          = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue        = "SyncForever"
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type point struct{ X, Y int32 }

type msg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	Private uint32
}

type notifyIconData struct {
	Size            uint32
	HWnd            uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUIDItem        [16]byte
	BalloonIcon     uintptr
}

func backgroundSupported() bool { return true }

// winTray is the SyncForever icon in the notification area, next to the clock.
type winTray struct {
	mu        sync.Mutex
	hwnd      uintptr
	icon      uintptr
	tip       string
	status    string
	recreated uint32 // the message Explorer sends after it restarts
	onOpen    func()
	onSync    func()
	onUpdates func()
	onQuit    func()
}

var theTray *winTray // the window procedure has no other way to find it

func loadTrayIcon() uintptr {
	want, _, _ := procGetSystemMetrics.Call(smCxSmIcon)
	size := 16
	for _, candidate := range []int{16, 20, 24, 32, 40, 48, 64} {
		size = candidate
		if uintptr(candidate) >= want {
			break
		}
	}
	data, err := trayIcons.ReadFile(fmt.Sprintf("icons/tray-%d.png", size))
	if err != nil || len(data) == 0 {
		return 0
	}
	icon, _, _ := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), 1,
		0x00030000, uintptr(size), uintptr(size), 0)
	return icon
}

func copyUTF16(dst []uint16, text string) {
	encoded, _ := syscall.UTF16FromString(text)
	if len(encoded) > len(dst) {
		encoded = encoded[:len(dst)]
		encoded[len(encoded)-1] = 0
	}
	for i := range dst {
		dst[i] = 0
	}
	copy(dst, encoded)
}

func (t *winTray) data(flags uint32) *notifyIconData {
	d := &notifyIconData{HWnd: t.hwnd, ID: 1, Flags: flags, CallbackMessage: wmTray, Icon: t.icon}
	d.Size = uint32(unsafe.Sizeof(*d))
	return d
}

func (t *winTray) add() bool {
	t.mu.Lock()
	d := t.data(nifMessage | nifIcon | nifTip)
	copyUTF16(d.Tip[:], t.tip)
	t.mu.Unlock()
	ok, _, _ := procShellNotifyIcon.Call(nimAdd, uintptr(unsafe.Pointer(d)))
	return ok != 0
}

// SetStatus changes the text shown when the pointer rests on the icon, and atop its menu.
func (t *winTray) SetStatus(text string) {
	t.mu.Lock()
	t.status = text
	t.tip = "SyncForever: " + text
	d := t.data(nifTip)
	copyUTF16(d.Tip[:], t.tip)
	t.mu.Unlock()
	procShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(d)))
}

// Notify shows a short Windows notification.
func (t *winTray) Notify(title, text string, warning bool) {
	t.mu.Lock()
	d := t.data(nifInfo)
	t.mu.Unlock()
	copyUTF16(d.InfoTitle[:], title)
	copyUTF16(d.Info[:], text)
	d.InfoFlags = niifInfo | niifNoSound
	if warning {
		d.InfoFlags = niifWarning
	}
	procShellNotifyIcon.Call(nimModify, uintptr(unsafe.Pointer(d)))
}

// Close removes the icon.
func (t *winTray) Close() { procPostMessage.Call(t.hwnd, wmClose, 0, 0) }

func (t *winTray) showMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	add := func(flags, id uintptr, text string) {
		label, _ := syscall.UTF16PtrFromString(text)
		procAppendMenu.Call(menu, flags, id, uintptr(unsafe.Pointer(label)))
	}
	t.mu.Lock()
	status := t.status
	t.mu.Unlock()
	if status != "" {
		add(mfString|mfGrayed, 0, status)
		add(mfSeparator, 0, "")
	}
	add(mfString, menuOpen, "Open SyncForever")
	add(mfString, menuSync, "Sync now")
	add(mfString, menuUpdates, "Check for updates")
	add(mfSeparator, 0, "")
	add(mfString, menuQuit, "Quit SyncForever")
	procSetMenuDefaultItem.Call(menu, menuOpen, 0)
	var at point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&at)))
	procSetForegroundWindow.Call(t.hwnd) // so the menu closes when clicking elsewhere
	choice, _, _ := procTrackPopupMenu.Call(menu, tpmReturnCmd|tpmRightButton|tpmBottomAlign,
		uintptr(at.X), uintptr(at.Y), 0, t.hwnd, 0)
	procPostMessage.Call(t.hwnd, wmNull, 0, 0)
	switch choice {
	case menuOpen:
		go t.onOpen()
	case menuSync:
		go t.onSync()
	case menuUpdates:
		go t.onUpdates()
	case menuQuit:
		go t.onQuit()
	}
}

func trayWindowProc(hwnd, message, wParam, lParam uintptr) uintptr {
	t := theTray
	if t != nil {
		switch {
		case message == wmTray:
			switch lParam & 0xffff {
			case wmLButtonUp, ninBalloonClick: // a double-click is two of these; onOpen copes
				go t.onOpen()
			case wmRButtonUp:
				t.showMenu()
			}
			return 0
		case message == wmClose:
			d := t.data(0)
			procShellNotifyIcon.Call(nimDelete, uintptr(unsafe.Pointer(d)))
			procDestroyWindow.Call(hwnd)
			procPostQuitMessage.Call(0)
			return 0
		case t.recreated != 0 && uint32(message) == t.recreated:
			t.add() // Explorer restarted and forgot the icon
			return 0
		}
	}
	result, _, _ := procDefWindowProc.Call(hwnd, message, wParam, lParam)
	return result
}

var registerClass sync.Once
var windowProc = syscall.NewCallback(trayWindowProc)

// startTray shows the icon. Its menu calls the given functions.
func startTray(status string, onOpen, onSync, onUpdates, onQuit func()) (trayIcon, error) {
	t := &winTray{status: status, tip: "SyncForever: " + status, onOpen: onOpen, onSync: onSync, onUpdates: onUpdates, onQuit: onQuit}
	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread() // a window's messages arrive on the thread that made it
		defer runtime.UnlockOSThread()
		instance, _, _ := procGetModuleHandle.Call(0)
		className, _ := syscall.UTF16PtrFromString("SyncForeverTray")
		registerClass.Do(func() {
			class := wndClassEx{WndProc: windowProc, Instance: instance, ClassName: className}
			class.Size = uint32(unsafe.Sizeof(class))
			procRegisterClassEx.Call(uintptr(unsafe.Pointer(&class)))
		})
		title, _ := syscall.UTF16PtrFromString("SyncForever tray") // not the app window's title
		hwnd, _, err := procCreateWindowEx.Call(0, uintptr(unsafe.Pointer(className)), uintptr(unsafe.Pointer(title)),
			0, 0, 0, 0, 0, 0, 0, instance, 0)
		if hwnd == 0 {
			ready <- fmt.Errorf("couldn't make the icon's window (%v)", err)
			return
		}
		t.hwnd = hwnd
		t.icon = loadTrayIcon()
		name, _ := syscall.UTF16PtrFromString("TaskbarCreated")
		recreated, _, _ := procRegisterWindowMessage.Call(uintptr(unsafe.Pointer(name)))
		t.recreated = uint32(recreated)
		theTray = t
		if !t.add() {
			theTray = nil
			procDestroyWindow.Call(hwnd)
			ready <- errors.New("Windows didn't accept the icon")
			return
		}
		ready <- nil
		var m msg
		for {
			result, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0)
			if result == 0 || int32(result) == -1 {
				break
			}
			procTranslateMessage.Call(uintptr(unsafe.Pointer(&m)))
			procDispatchMessage.Call(uintptr(unsafe.Pointer(&m)))
		}
		if theTray == t {
			theTray = nil
		}
	}()
	if err := <-ready; err != nil {
		return nil, err
	}
	return t, nil
}

// ---------------------------------------------------------------- starting with Windows

func openRunKey(access uintptr) (uintptr, error) {
	path, _ := syscall.UTF16PtrFromString(runKey)
	var key uintptr
	status, _, _ := procRegCreateKeyEx.Call(hkeyCurrentUser, uintptr(unsafe.Pointer(path)), 0, 0, 0, access, 0,
		uintptr(unsafe.Pointer(&key)), 0)
	if status != 0 {
		return 0, syscall.Errno(status)
	}
	return key, nil
}

func startupCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return `"` + exe + `" gui --background`, nil
}

// setStartup adds or removes SyncForever from the programs Windows starts at sign-in.
func setStartup(on bool) error {
	key, err := openRunKey(keySetValue)
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(key)
	name, _ := syscall.UTF16PtrFromString(runValue)
	if !on {
		status, _, _ := procRegDeleteValue.Call(key, uintptr(unsafe.Pointer(name)))
		if status != 0 && syscall.Errno(status) != syscall.ERROR_FILE_NOT_FOUND {
			return syscall.Errno(status)
		}
		return nil
	}
	command, err := startupCommand()
	if err != nil {
		return err
	}
	return setRunValue(key, name, command)
}

func setRunValue(key uintptr, name *uint16, command string) error {
	data, _ := syscall.UTF16FromString(command)
	status, _, _ := procRegSetValueEx.Call(key, uintptr(unsafe.Pointer(name)), 0, regSZ,
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
	if status != 0 {
		return syscall.Errno(status)
	}
	return nil
}

// startupEntry returns what Windows runs for SyncForever at sign-in, or "" if nothing.
func startupEntry() string {
	key, err := openRunKey(keyQueryValue)
	if err != nil {
		return ""
	}
	defer procRegCloseKey.Call(key)
	name, _ := syscall.UTF16PtrFromString(runValue)
	buffer := make([]uint16, 1024)
	size := uint32(len(buffer) * 2)
	var kind uint32
	status, _, _ := procRegQueryValueEx.Call(key, uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&kind)),
		uintptr(unsafe.Pointer(&buffer[0])), uintptr(unsafe.Pointer(&size)))
	if status != 0 || kind != regSZ {
		return ""
	}
	return syscall.UTF16ToString(buffer)
}

// screenHeight is the height a maximized window gets (the screen without the taskbar).
func screenHeight() int {
	height, _, _ := procGetSystemMetrics.Call(62) // SM_CYMAXIMIZED
	return int(height)
}

// focusWindow brings SyncForever's window to the front if it is open, and says whether it was.
// The window is a browser app window (Edge, Chrome and Brave share one window class) whose
// title is the page's title.
func focusWindow() bool {
	class, _ := syscall.UTF16PtrFromString("Chrome_WidgetWin_1")
	title, _ := syscall.UTF16PtrFromString("SyncForever")
	hwnd, _, _ := procFindWindow.Call(uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		return false
	}
	if minimized, _, _ := procIsIconic.Call(hwnd); minimized != 0 {
		procShowWindow.Call(hwnd, 9) // SW_RESTORE
	}
	procSetForegroundWindow.Call(hwnd)
	return true
}
