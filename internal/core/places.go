package core

import (
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

// ---------------------------------------------------------------- friendly names for places and times

// PlaceName names where backups are kept the way a player thinks of it: "Google Drive",
// "your NAS (nas.local)", or "the Backups folder", instead of a long path or address.
func PlaceName(storage, dir string, dav *WebDAV) string {
	if storage == "webdav" {
		if dav != nil {
			if u, err := url.Parse(dav.URL); err == nil && u.Hostname() != "" {
				return "your NAS (" + u.Hostname() + ")"
			}
		}
		return "your NAS"
	}
	path := strings.ToLower(strings.ReplaceAll(dir, `\`, "/"))
	for _, known := range []struct{ marker, name string }{
		{"onedrive", "OneDrive"}, {"dropbox", "Dropbox"}, {"google drive", "Google Drive"},
		{"googledrive", "Google Drive"}, {"/my drive", "Google Drive"}, {":/my drive", "Google Drive"},
		{"synologydrive", "Synology Drive"}, {"com~apple~clouddocs", "iCloud Drive"}, {"iclouddrive", "iCloud Drive"},
		{"pcloud", "pCloud"}, {"mega", "MEGA"}, {"nextcloud", "Nextcloud"}, {"box", "Box"},
	} {
		if containsPart(path, known.marker) {
			return known.name
		}
	}
	slashed := strings.ReplaceAll(dir, `\`, "/")
	if rest, ok := strings.CutPrefix(slashed, "//"); ok { // a shared folder on another computer: \\server\share
		if server, _, _ := strings.Cut(rest, "/"); server != "" {
			return "the shared folder on " + server
		}
	}
	name := filepath.Base(strings.TrimRight(slashed, "/"))
	if name == "" || name == "." || name == "/" || name == `\` || strings.HasSuffix(name, ":") {
		return "the folder " + dir
	}
	return "the " + name + " folder"
}

// containsPart says whether a marker is in a path as a whole name, or the start of one
// ("OneDrive - Contoso", "Dropbox (Personal)"), so "box" doesn't match "Xbox".
func containsPart(path, marker string) bool {
	if strings.HasPrefix(marker, "/") || strings.HasPrefix(marker, ":") {
		return strings.Contains(path, marker+"/") || strings.HasSuffix(path, marker)
	}
	for _, part := range strings.Split(path, "/") {
		if part == marker || strings.HasPrefix(part, marker+" ") || strings.HasPrefix(part, marker+"-") ||
			strings.HasPrefix(part, marker+"(") || strings.HasPrefix(part, marker+"_") ||
			(len(marker) > 4 && strings.HasPrefix(part, marker)) {
			return true
		}
	}
	return false
}

// StorageName names where this PC's backups are kept, e.g. "Google Drive".
func (s *Session) StorageName() string { return PlaceName(s.Cfg.Storage, s.Cfg.CloudDir, s.Cfg.WebDAV) }

// ExtraName names the second place this PC copies its backups to, or "" if none.
func (s *Session) ExtraName() string {
	if s.Cfg.Extra == nil {
		return ""
	}
	return PlaceName(s.Cfg.Extra.Storage, s.Cfg.Extra.Dir, s.Cfg.Extra.WebDAV)
}

// ShortWhen is a date and time that reads easily: "Today, 21:58", "Yesterday, 08:15",
// "Thu 10 Dec, 21:58", or with the year when it isn't this year.
func ShortWhen(epoch int64, now time.Time) string {
	t := time.Unix(epoch, 0).In(now.Location())
	day := func(x time.Time) time.Time { y, m, d := x.Date(); return time.Date(y, m, d, 0, 0, 0, 0, x.Location()) }
	switch day(now).Sub(day(t)).Hours() {
	case 0:
		return "Today, " + t.Format("15:04")
	case 24:
		return "Yesterday, " + t.Format("15:04")
	}
	if t.Year() == now.Year() {
		return t.Format("Mon 2 Jan, 15:04")
	}
	return t.Format("Mon 2 Jan 2006, 15:04")
}
