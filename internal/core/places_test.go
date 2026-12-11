package core

import (
	"testing"
	"time"
)

func TestPlaceName(t *testing.T) {
	for _, c := range []struct{ storage, dir, url, want string }{
		{"folder", `C:\Users\Sam\OneDrive`, "", "OneDrive"},
		{"folder", `C:\Users\Sam\OneDrive - Contoso\Games`, "", "OneDrive"},
		{"folder", `G:\My Drive`, "", "Google Drive"},
		{"folder", `/Users/sam/Library/CloudStorage/GoogleDrive-sam/My Drive`, "", "Google Drive"},
		{"folder", `C:\Users\Sam\Dropbox (Personal)`, "", "Dropbox"},
		{"folder", `/Users/sam/Library/Mobile Documents/com~apple~CloudDocs`, "", "iCloud Drive"},
		{"folder", `C:\Users\Sam\SynologyDrive`, "", "Synology Drive"},
		{"folder", `\\NAS\Backups`, "", "the shared folder on NAS"},
		{"folder", `D:\Xbox\Saves`, "", "the Saves folder"},
		{"folder", `D:\`, "", `the folder D:\`},
		{"webdav", "", "https://nas.local:5006/dav", "your NAS (nas.local)"},
		{"webdav", "", "", "your NAS"},
	} {
		var dav *WebDAV
		if c.url != "" {
			dav = &WebDAV{URL: c.url}
		}
		if got := PlaceName(c.storage, c.dir, dav); got != c.want {
			t.Errorf("PlaceName(%q, %q) = %q, want %q", c.storage, c.dir+c.url, got, c.want)
		}
	}
}

func TestShortWhen(t *testing.T) {
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.Local)
	for _, c := range []struct {
		at   time.Time
		want string
	}{
		{time.Date(2026, 12, 11, 8, 5, 30, 0, time.Local), "Today, 08:05"},
		{time.Date(2026, 12, 10, 21, 58, 24, 0, time.Local), "Yesterday, 21:58"},
		{time.Date(2026, 12, 3, 21, 58, 0, 0, time.Local), "Thu 3 Dec, 21:58"},
		{time.Date(2025, 12, 3, 21, 58, 0, 0, time.Local), "Wed 3 Dec 2025, 21:58"},
	} {
		if got := ShortWhen(c.at.Unix(), now); got != c.want {
			t.Errorf("ShortWhen(%v) = %q, want %q", c.at, got, c.want)
		}
	}
}
