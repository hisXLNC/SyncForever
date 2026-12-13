package core

import (
	"path/filepath"
	"strings"
	"time"
)

// ---------------------------------------------------------------- how often to back up
//
// A backup is made by itself every time the game closes, unless the player chose at most once a
// day or once a week. Then changes stay on this PC until the next backup is due, and the other
// PCs get them then. Sync now always backs up straight away. (How many of those backups are
// kept is a separate choice: see every.go.)

// PaceChoices are the values of Options.Pace, in the order they are offered.
var PaceChoices = []string{"", "day", "week"}

// CheckPace tidies how often to back up: "" (every time the game closes), "day" or "week".
func CheckPace(value string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(value))
	v = strings.TrimPrefix(strings.TrimPrefix(v, "once a "), "once-a-")
	switch v {
	case "", "close", "closes", "always", "each", "every-time", "everytime", "game-close":
		return "", nil
	case "day", "daily":
		return "day", nil
	case "week", "weekly":
		return "week", nil
	}
	return "", errf("Use:  set backup-pace close|day|week")
}

// PaceText words how often a backup is made by itself.
func PaceText(pace string) string {
	switch pace {
	case "day":
		return "at most once a day"
	case "week":
		return "at most once a week"
	}
	return "every time the game closes"
}

// nameTime reads when a backup was made from its file name ("20250101-120000_Desktop.zip", UTC).
func nameTime(name string) (time.Time, bool) {
	name = filepath.Base(name)
	if len(name) < 15 {
		return time.Time{}, false
	}
	when, err := time.Parse("20060102-150405", name[:15])
	return when, err == nil
}

func sameDay(a, b time.Time) bool {
	ya, ma, da := a.Date()
	yb, mb, db := b.Date()
	return ya == yb && ma == mb && da == db
}

// ownNewest is when this PC last made a backup that is still there, if it has one.
func (s *Session) ownNewest() (time.Time, bool) {
	var newest time.Time
	found := false
	consider := func(name string) {
		if !samePC(pcOfName(name), s.Cfg.PCName) {
			return
		}
		if when, ok := nameTime(name); ok && (!found || when.After(newest)) {
			newest, found = when, true
		}
	}
	for _, snap := range s.ListSnapshots() {
		consider(snap)
	}
	if s.remote != nil {
		for name := range s.remote.names {
			consider(name)
		}
	}
	return newest, found
}

// backupDue says whether a backup made by itself is due at now. When it isn't, next words when
// it will be ("tomorrow", "on Monday 21 December").
func (s *Session) backupDue(now time.Time) (due bool, next string) {
	if s.Opt.Pace == "" {
		return true, ""
	}
	last, ok := s.ownNewest()
	if !ok {
		return true, ""
	}
	switch s.Opt.Pace {
	case "day":
		if !sameDay(last.In(now.Location()), now) {
			return true, ""
		}
		return false, "tomorrow"
	case "week":
		nextTime := last.Add(7 * 24 * time.Hour)
		if !now.Before(nextTime) {
			return true, ""
		}
		if sameDay(nextTime.In(now.Location()), now.AddDate(0, 0, 1)) {
			return false, "tomorrow"
		}
		return false, "on " + nextTime.In(now.Location()).Format("Monday 2 January")
	}
	return true, ""
}

// heldBack is what a sync made by itself says when the changes stay on this PC for now.
func (s *Session) heldBack(next string) error {
	s.say("Your changes are kept on this PC. Backups are made %s, so the next one is made %s. "+
		"Use Sync now to back up straight away.", PaceText(s.Opt.Pace), next)
	return nil
}

// SetPace chooses how often a backup is made by itself. It applies to every PC.
func (s *Session) SetPace(value string) error {
	pace, err := CheckPace(value)
	if err != nil {
		return err
	}
	before := s.Opt.Pace
	s.Opt.Pace = pace
	if err := s.saveSharedOptions(); err != nil {
		s.Opt.Pace = before
		return err
	}
	s.say("Backups are now made %s (for every PC). Sync now always backs up straight away.", PaceText(pace))
	if pace != "" {
		s.say("Changes made in between stay on each PC until its next backup, so your other PCs get them then.")
	}
	return nil
}
