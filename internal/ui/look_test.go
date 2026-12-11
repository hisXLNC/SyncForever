package ui

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hisXLNC/SyncForever/internal/core"
)

// The window's look is decided once: every colour, text size, corner and shadow has a name at
// the top of the stylesheet in index.html, and the rest of the page uses only those names.
// This fails when something goes round them, and says which line, so the next change adds a
// name there (or uses one that exists) instead of inventing a value.
func TestWindowUsesOnlyTheNamedLook(t *testing.T) {
	html := string(page)
	styleStart, styleEnd := strings.Index(html, "<style>"), strings.Index(html, "</style>")
	const endOfLook = "/* ---- end of the look ---- */"
	look := strings.Index(html, endOfLook)
	if styleStart < 0 || styleEnd < 0 || look < styleStart || look > styleEnd {
		t.Fatalf("index.html should have one <style> that starts with the named look and the line %q", endOfLook)
	}
	inRules := func(at int) bool { return at > look && at < styleEnd }
	inPage := func(at int) bool { return at < styleStart || at > styleEnd }
	checks := []struct {
		what  string
		where func(int) bool
		rx    *regexp.Regexp
	}{
		{"a colour written out", inRules, regexp.MustCompile(`#(?:[0-9A-Fa-f]{8}|[0-9A-Fa-f]{6}|[0-9A-Fa-f]{3})\b`)},
		{"a shade or gradient written out", inRules, regexp.MustCompile(`rgba?\(|hsla?\(|gradient\(`)},
		{"a text size written out", inRules, regexp.MustCompile(`font-size:\s*[0-9.]|font:\s*[0-9]`)},
		{"a corner written out", inRules, regexp.MustCompile(`border-radius:\s*(?:[1-9.]|0[0-9.])`)},
		{"capitals for a label (use sentence case)", inRules, regexp.MustCompile(`text-transform:\s*uppercase`)},
		{"a style written into the page (use a class)", inPage, regexp.MustCompile(`\bstyle\s*=\s*["'{]|\.style\.`)},
		{"a colour written into the page", inPage, regexp.MustCompile(`#(?:[0-9A-Fa-f]{6}|[0-9A-Fa-f]{3})\b[;"'\s)]`)},
	}
	for _, c := range checks {
		for _, m := range c.rx.FindAllStringIndex(html, -1) {
			if c.where(m[0]) {
				line := strings.Count(html[:m[0]], "\n") + 1
				t.Errorf("index.html line %d: %s (%q). Use a name from the top of the stylesheet, or add one there.", line, c.what, html[m[0]:m[1]])
			}
		}
	}
}

// Every name the page uses is one the look defines, so a typo can't quietly fall back to nothing.
func TestWindowNamesAreAllDefined(t *testing.T) {
	html := string(page)
	defined := map[string]bool{}
	for _, m := range regexp.MustCompile(`(--[a-z0-9-]+)\s*:`).FindAllStringSubmatch(html, -1) {
		defined[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`var\((--[a-z0-9-]+)`).FindAllStringSubmatch(html, -1) {
		if !defined[m[1]] {
			t.Errorf("index.html uses %s, which isn't defined", m[1])
		}
	}
}

// Restore says when a backup was made the same way Home does, with seconds only to tell two apart.
func TestBackupTimesReadLikeHome(t *testing.T) {
	now := time.Date(2026, 12, 11, 22, 0, 0, 0, time.Local)
	at := func(h, m, s int) int64 { return time.Date(2026, 12, 11, h, m, s, 0, time.Local).Unix() }
	list := []core.BackupInfo{{Time: at(21, 58, 40)}, {Time: at(21, 58, 5)}, {Time: at(20, 15, 0)}, {Time: at(20, 15, 0) - 86400}}
	nameTimes(list, now)
	want := []string{"Today, 21:58:40", "Today, 21:58:05", "Today, 20:15", "Yesterday, 20:15"}
	for i, b := range list {
		if b.When != want[i] {
			t.Errorf("backup %d reads %q, want %q", i, b.When, want[i])
		}
	}
}
