package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Not the game: crash reporters and popular addon tools whose names start with "wow".
var helperProcesses = []string{"blizzarderror", "crash", "repair", "wowup", "wowhead", "wowanalyzer", "wowmatrix"}

var (
	flavorFolder = regexp.MustCompile(`^_\w+_$`)
	wowStem      = regexp.MustCompile(`^wow[\w-]*$`)
	wowExeInLine = regexp.MustCompile(`(^|[\\/ ])wow[\w-]*\.exe\b`)
	shells       = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "fish": true, "ksh": true}
)

// ParseTasklist returns the program names from 'tasklist /fo csv /nh' output.
func ParseTasklist(text string) []string {
	var names []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, `"`) && strings.Contains(line, `","`) {
			names = append(names, strings.Trim(strings.SplitN(line, `","`, 2)[0], `"`))
		}
	}
	return names
}

func runQuiet(timeout time.Duration, name string, args ...string) string {
	cmd := exec.Command(name, args...)
	quiet(cmd)
	done := make(chan []byte, 1)
	go func() {
		out, _ := cmd.Output()
		done <- out
	}()
	select {
	case out := <-done:
		return string(out)
	case <-time.After(timeout):
		if cmd.Process != nil {
			cmd.Process.Kill()
		}
		return ""
	}
}

// systemProcesses lists every running program. It fails if the list can't be obtained.
func (a *App) systemProcesses() ([]Proc, error) {
	var found []Proc
	if a.Windows {
		for _, name := range ParseTasklist(runQuiet(30*time.Second, "tasklist", "/fo", "csv", "/nh")) {
			found = append(found, Proc{0, name})
		}
		if len(found) == 0 { // tasklist missing or blocked: ask PowerShell instead
			out := runQuiet(60*time.Second, "powershell", "-NoProfile", "-Command",
				"Get-Process | ForEach-Object { $_.ProcessName }")
			for _, line := range strings.Split(out, "\n") {
				if line = strings.TrimSpace(line); line != "" {
					found = append(found, Proc{0, line})
				}
			}
		}
	} else {
		for _, line := range strings.Split(runQuiet(30*time.Second, "ps", "-A", "-o", "pid=,command="), "\n") {
			fields := strings.SplitN(strings.TrimSpace(line), " ", 2)
			if len(fields) == 2 {
				if pid, err := strconv.Atoi(fields[0]); err == nil && strings.TrimSpace(fields[1]) != "" {
					found = append(found, Proc{pid, strings.TrimSpace(fields[1])})
				}
			}
		}
	}
	if len(found) == 0 {
		return nil, errf("Couldn't check whether WoW is running, so nothing was synced to be safe. " +
			"Close the game and try again.")
	}
	return found, nil
}

func isHelper(lower string) bool {
	for _, helper := range helperProcesses {
		if strings.Contains(lower, helper) {
			return true
		}
	}
	return false
}

// FindGameProcess returns the name of a running WoW process, or "". It errs on the side of
// "running", and fails when the process list can't be read: not knowing is treated as unsafe.
func (a *App) FindGameProcess(wowDir string) (string, error) {
	procs, err := a.ListProcesses()
	if err != nil {
		return "", err
	}
	if len(procs) == 0 {
		return "", errf("Couldn't check whether WoW is running, so nothing was synced to be safe.")
	}
	if a.Windows {
		ours := map[string]bool{}
		matches, _ := filepath.Glob(filepath.Join(wowDir, "*.exe"))
		for _, exe := range matches {
			ours[strings.ToLower(strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe)))] = true
		}
		for _, p := range procs {
			stem := strings.TrimSuffix(strings.ToLower(p.Command), ".exe")
			if isHelper(stem) || strings.HasPrefix(stem, "syncforever") {
				continue // helpers, and this program itself if it was put in the game folder
			}
			if ours[stem] || wowStem.MatchString(stem) {
				return p.Command, nil
			}
		}
		return "", nil
	}
	folder := strings.ToLower(wowDir)
	for _, p := range procs {
		lower := strings.ToLower(p.Command)
		if p.PID == os.Getpid() || isHelper(lower) {
			continue
		}
		program := strings.TrimLeft(lower[strings.LastIndex(strings.SplitN(lower, " ", 2)[0], "/")+1:], "-")
		program = strings.SplitN(program, " ", 2)[0]
		if shells[program] {
			continue // a script that merely mentions the game; the game itself is its own process
		}
		if strings.Contains(lower, folder) || strings.Contains(lower, "world of warcraft.app/contents/macos") ||
			wowExeInLine.MatchString(lower) {
			name := p.Command[strings.LastIndex(p.Command, "/")+1:]
			if len(name) > 60 {
				name = name[:60]
			}
			return name, nil
		}
	}
	return "", nil
}

// GameRunning is true if WoW is running, or if that can't be determined.
func (a *App) GameRunning(wowDir string) bool {
	name, err := a.FindGameProcess(wowDir)
	return err != nil || name != ""
}

// LooksLikeGameFolder reports whether a folder could be a WoW install.
func LooksLikeGameFolder(folder string) bool {
	for _, name := range []string{"WTF", "Interface", "Data"} {
		if isDir(filepath.Join(folder, name)) {
			return true
		}
	}
	for _, pattern := range []string{"*.exe", "*.app"} {
		if matches, _ := filepath.Glob(filepath.Join(folder, pattern)); len(matches) > 0 {
			return true
		}
	}
	return false
}

// GameExecutables lists the programs in the game folder that start the game.
func (a *App) GameExecutables(wowDir string) []string {
	if a.Mac {
		matches, _ := filepath.Glob(filepath.Join(wowDir, "*.app"))
		sort.Strings(matches)
		return matches
	}
	matches, _ := filepath.Glob(filepath.Join(wowDir, "*.exe"))
	var found []string
	for _, exe := range matches {
		lower := strings.ToLower(filepath.Base(exe))
		skip := false
		for _, word := range []string{"crash", "error", "voice", "repair", "launcher", "syncforever"} {
			skip = skip || strings.Contains(lower, word)
		}
		if !skip {
			found = append(found, exe)
		}
	}
	sort.Strings(found)
	return found
}

var pathInFile = regexp.MustCompile(`[A-Za-z]:[/\\][^\x00-\x1f"<>|*?:]{3,200}`)

// PathsInBattleNetFile pulls install folders out of Battle.net's own record of installed games.
func PathsInBattleNetFile(data []byte) []string {
	var found []string
	for _, match := range pathInFile.FindAll(data, -1) {
		text := string(match)
		if i := strings.Index(strings.ToLower(text), "world of warcraft"); i >= 0 {
			found = append(found, filepath.FromSlash(text[:i+len("world of warcraft")]))
		}
	}
	return found
}

// FlavorsIn lists the game folders (_forever_, _retail_, ...) inside World of Warcraft folders,
// with _forever_ first.
func FlavorsIn(bases []string) []string {
	seen := map[string]bool{}
	var found []string
	for _, base := range bases {
		entries, _ := os.ReadDir(base)
		for _, entry := range entries {
			path := filepath.Join(base, entry.Name())
			if entry.IsDir() && flavorFolder.MatchString(entry.Name()) && !seen[strings.ToLower(path)] &&
				LooksLikeGameFolder(path) {
				seen[strings.ToLower(path)] = true
				found = append(found, path)
			}
		}
	}
	sort.SliceStable(found, func(i, j int) bool {
		fi := strings.EqualFold(filepath.Base(found[i]), "_forever_")
		fj := strings.EqualFold(filepath.Base(found[j]), "_forever_")
		return fi && !fj
	})
	return found
}

// wowFoldersUnder looks for folders named World of Warcraft up to depth levels below a folder.
func wowFoldersUnder(root string, depth int) []string {
	var found []string
	entries, _ := os.ReadDir(root)
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") ||
			strings.EqualFold(name, "Windows") {
			continue
		}
		path := filepath.Join(root, name)
		if strings.EqualFold(name, "World of Warcraft") {
			found = append(found, path)
		} else if depth > 1 {
			found = append(found, wowFoldersUnder(path, depth-1)...)
		}
	}
	return found
}

// DetectWowDirs finds game folders (the ones that hold WTF and Interface) on this PC: it asks
// Windows and Battle.net where the game was installed and looks in the usual places on every drive.
func (a *App) DetectWowDirs() []string {
	var bases []string
	home, _ := os.UserHomeDir()
	switch {
	case a.Windows:
		for _, key := range []string{`HKLM\SOFTWARE\WOW6432Node\Blizzard Entertainment\World of Warcraft`,
			`HKLM\SOFTWARE\Blizzard Entertainment\World of Warcraft`} {
			for _, line := range strings.Split(runQuiet(5*time.Second, "reg", "query", key, "/v", "InstallPath"), "\n") {
				if i := strings.Index(line, "REG_SZ"); i >= 0 {
					path := strings.TrimRight(strings.TrimSpace(line[i+len("REG_SZ"):]), `\/`)
					if flavorFolder.MatchString(filepath.Base(path)) {
						path = filepath.Dir(path)
					}
					bases = append(bases, path)
				}
			}
		}
		programData := os.Getenv("ProgramData")
		if programData == "" {
			programData = `C:\ProgramData`
		}
		if data, err := os.ReadFile(filepath.Join(programData, "Battle.net", "Agent", "product.db")); err == nil {
			bases = append(bases, PathsInBattleNetFile(data)...)
		}
		for _, drive := range "CDEFGHIJKLMNOPQRSTUVWXYZ" {
			root := string(drive) + `:\`
			if isDir(root) {
				for _, sub := range []string{"Program Files (x86)", "Program Files", "Games", "Blizzard", ""} {
					bases = append(bases, filepath.Join(root, sub, "World of Warcraft"))
				}
				bases = append(bases, wowFoldersUnder(root, 2)...)
			}
		}
	case a.Mac:
		bases = append(bases, "/Applications/World of Warcraft", filepath.Join(home, "Applications", "World of Warcraft"))
	default:
		bases = append(bases, filepath.Join(home, "Games", "World of Warcraft"))
		for _, prefix := range []string{filepath.Join(home, ".wine"), filepath.Join(home, "Games")} {
			bases = append(bases, wowFoldersUnder(prefix, 4)...)
		}
	}
	return FlavorsIn(bases)
}

// DetectCloudDirs suggests folders that a cloud drive app keeps in sync.
func (a *App) DetectCloudDirs() []string {
	home, _ := os.UserHomeDir()
	candidates := []string{os.Getenv("OneDrive"), os.Getenv("OneDriveConsumer"), os.Getenv("OneDriveCommercial"),
		filepath.Join(home, "OneDrive"), filepath.Join(home, "Dropbox"), filepath.Join(home, "Google Drive"),
		filepath.Join(home, "My Drive"), filepath.Join(home, "SynologyDrive"),
		filepath.Join(home, "Library", "Mobile Documents", "com~apple~CloudDocs"), filepath.Join(home, "iCloudDrive")}
	if a.Windows {
		for _, drive := range "GHIJ" {
			candidates = append(candidates, string(drive)+`:\My Drive`)
		}
	}
	entries, _ := os.ReadDir(filepath.Join(home, "Library", "CloudStorage"))
	for _, entry := range entries {
		path := filepath.Join(home, "Library", "CloudStorage", entry.Name())
		if isDir(filepath.Join(path, "My Drive")) {
			path = filepath.Join(path, "My Drive")
		}
		candidates = append(candidates, path)
	}
	seen := map[string]bool{}
	var found []string
	for _, c := range candidates {
		if c != "" && isDir(c) && !seen[strings.ToLower(c)] {
			seen[strings.ToLower(c)] = true
			found = append(found, c)
		}
	}
	return found
}
