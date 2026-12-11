package core

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ---------------------------------------------------------------- how often a backup is kept

// Syncing always happens right away. This only decides how many backups are kept as points to go
// back to: with one a day, a PC's later backup on the same day replaces its earlier one, so the
// backups kept stretch back over days instead of over the last few syncs.

// Every value, in order, with its words for the player.
var EveryChoices = []string{"", "hour", "day", "week"}

var everyLabel = map[string]string{"": "every sync", "hour": "one per hour", "day": "one per day", "week": "one per week"}

// EveryLabel says how often a backup is kept, in plain words.
func EveryLabel(every string) string { return everyLabel[every] }

// CheckEvery turns what the player typed into one of EveryChoices.
func CheckEvery(value string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(value))
	v = strings.TrimPrefix(strings.TrimPrefix(v, "one per "), "once a ")
	switch v {
	case "", "sync", "every", "every-sync", "always", "each", "all":
		return "", nil
	case "hour", "hourly":
		return "hour", nil
	case "day", "daily":
		return "day", nil
	case "week", "weekly":
		return "week", nil
	}
	return "", errf("Use:  set backup-every sync|hour|day|week")
}

// periodOf names the hour, day or week a backup was made in, from its file name
// (20261211-135815_Desktop.zip). Names that don't fit get a period of their own.
func periodOf(name, every string) string {
	base := filepath.Base(name)
	if len(base) < 15 || base[8] != '-' {
		return base
	}
	switch every {
	case "hour":
		return base[:11]
	case "day":
		return base[:8]
	case "week":
		t, err := time.Parse("20060102", base[:8])
		if err != nil {
			return base
		}
		year, week := t.ISOWeek()
		return fmt.Sprintf("%dw%02d", year, week)
	}
	return base
}

// replaced lists the backups a newer one from the same PC in the same hour, day or week has
// replaced. Every PC's newest backup of each period stays, so the newest backup always does.
func replaced(names []string, every string) []string {
	if every == "" {
		return nil
	}
	sorted := append([]string{}, names...)
	sort.Slice(sorted, func(i, j int) bool { return filepath.Base(sorted[i]) < filepath.Base(sorted[j]) })
	newest := map[string]string{}
	for _, name := range sorted {
		key := strings.ToLower(SafeName(pcOfName(name))) + " " + periodOf(name, every)
		newest[key] = name
	}
	var out []string
	for _, name := range sorted {
		key := strings.ToLower(SafeName(pcOfName(name))) + " " + periodOf(name, every)
		if newest[key] != name {
			out = append(out, name)
		}
	}
	return out
}

// thinOut removes the backups in a folder that a newer one of the same period replaced.
func thinOut(folder, every string) {
	for _, old := range replaced(zipsIn(folder), every) {
		os.Remove(old)
	}
}

// SetEvery sets how often a backup is kept, for every PC.
func (s *Session) SetEvery(value string) error {
	every, err := CheckEvery(value)
	if err != nil {
		return err
	}
	s.Opt.Every = every
	if err := s.saveSharedOptions(); err != nil {
		return err
	}
	if !s.usesWebDAV() { // on a NAS, the upload step removes the replaced ones
		thinOut(s.SnapshotDir(), every)
	}
	thinOut(s.LocalCopies(), every) // this PC's own copies; the second place follows at the next backup
	if every == "" {
		s.say("Every sync now keeps its own backup (for every PC).")
	} else {
		s.say("Keeping %s from each PC: a later backup in the same %s replaces the earlier one. Your PCs still sync right away.",
			EveryLabel(every), every)
	}
	return nil
}
