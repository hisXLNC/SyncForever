// Package checks is SyncForever's self-test. Everything happens in a temporary folder with
// pretend game folders; the real game, settings and backups are never read or written.
// The same checks run under "go test" and from the program's own selftest command.
package checks

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hisXLNC/SyncForever/addon"
	"github.com/hisXLNC/SyncForever/internal/core"
)

const (
	account = "WTF/Account/MYACCOUNT"
	saved   = account + "/SavedVariables"
)

// Check is one named scenario.
type Check struct {
	Group, Name string
	Run         func(t *T)
}

// Result is how one check went.
type Result struct {
	Check   Check
	Failed  bool
	Skipped bool
	Message string
}

type stop struct{}

// T is handed to every check.
type T struct {
	failed, skipped bool
	messages        []string
	cleanups        []func()
}

func (t *T) Fatalf(format string, args ...any) {
	t.failed = true
	_, file, line, _ := runtime.Caller(1)
	t.messages = append(t.messages, fmt.Sprintf("%s:%d: ", filepath.Base(file), line)+fmt.Sprintf(format, args...))
	panic(stop{})
}

func (t *T) Skipf(format string, args ...any) {
	t.skipped = true
	t.messages = append(t.messages, fmt.Sprintf(format, args...))
	panic(stop{})
}

// RunOne runs a single check and tidies up after it.
func RunOne(c Check) (result Result) {
	t := &T{}
	result.Check = c
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(stop); !ok {
				t.failed = true
				t.messages = append(t.messages, fmt.Sprintf("crashed: %v", r))
			}
		}
		for i := len(t.cleanups) - 1; i >= 0; i-- {
			t.cleanups[i]()
		}
		result.Failed, result.Skipped, result.Message = t.failed, t.skipped && !t.failed, strings.Join(t.messages, "\n")
	}()
	c.Run(t)
	return
}

// RunAll runs every check, reporting each to out, and says whether all passed.
func RunAll(out io.Writer) bool {
	failed, skippedCount := 0, 0
	for _, c := range All() {
		r := RunOne(c)
		switch {
		case r.Failed:
			failed++
			fmt.Fprintf(out, "FAILED  %s: %s\n        %s\n", c.Group, c.Name, strings.ReplaceAll(r.Message, "\n", "\n        "))
		case r.Skipped:
			skippedCount++
			fmt.Fprintf(out, "skipped %s: %s (%s)\n", c.Group, c.Name, r.Message)
		default:
			fmt.Fprintf(out, "ok      %s: %s\n", c.Group, c.Name)
		}
	}
	fmt.Fprintf(out, "\n%d checks, %d failed, %d skipped\n", len(All()), failed, skippedCount)
	return failed == 0
}

// ---------------------------------------------------------------- pretend PCs

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *lockedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

type env struct {
	t         *T
	tmp       string
	cloud     string
	out       *lockedBuffer
	mu        sync.Mutex
	procs     []core.Proc
	procsErr  error
	windows   bool
	questions []string
	answer    string // "" means no question is expected
	pick      func(prompt string, choices []core.Choice) string
}

type pc struct {
	name, home, game, wtf string
	app                   *core.App
	e                     *env
}

func newEnv(t *T) *env {
	tmp, err := os.MkdirTemp("", "syncforever-selftest-")
	if err != nil {
		t.Fatalf("no temporary folder: %v", err)
	}
	if resolved, err := filepath.EvalSymlinks(tmp); err == nil {
		tmp = resolved
	}
	e := &env{t: t, tmp: tmp, cloud: filepath.Join(tmp, "cloud drive"), out: &lockedBuffer{},
		windows: runtime.GOOS == "windows"}
	os.MkdirAll(e.cloud, 0o755)
	e.gameOff()
	t.cleanups = append(t.cleanups, func() {
		filepath.WalkDir(tmp, func(path string, d os.DirEntry, err error) error {
			if err == nil {
				os.Chmod(path, 0o700)
			}
			return nil
		})
		os.RemoveAll(tmp)
	})
	return e
}

func (e *env) listProcesses() ([]core.Proc, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]core.Proc(nil), e.procs...), e.procsErr
}

func (e *env) setProcs(procs []core.Proc, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.procs, e.procsErr = procs, err
}

func (e *env) gameOn() {
	command := `/games/wine C:\WoW\Wow.exe`
	if e.windows {
		command = "Wow.exe"
	}
	e.setProcs([]core.Proc{{PID: 1, Command: "explorer.exe"}, {PID: 4321, Command: command}}, nil)
}

func (e *env) gameOff() {
	e.setProcs([]core.Proc{{PID: 1, Command: "explorer.exe"}, {PID: 2, Command: "chrome.exe"}}, nil)
}

func (e *env) ask(prompt string, choices []core.Choice) (string, error) {
	if e.pick != nil {
		return e.pick(prompt, choices), nil
	}
	if e.answer == "" {
		e.t.Fatalf("SyncForever asked a question when none was expected: %s", prompt)
	}
	e.questions = append(e.questions, prompt)
	for _, c := range choices {
		if c.Key == e.answer {
			return c.Key, nil
		}
	}
	e.t.Fatalf("no choice %q in %v", e.answer, choices)
	return "", nil
}

func (e *env) newApp(home string) *core.App {
	app := core.NewApp()
	app.Home = home
	app.Out = e.out
	app.Ask = e.ask
	app.ListProcesses = e.listProcesses
	app.Settle = 0
	app.PollEvery = 50 * time.Millisecond
	app.Windows = e.windows
	app.Mac = false
	app.AddonFS = addon.Files
	return app
}

// pcAt describes a pretend PC without creating anything.
func (e *env) pcAt(name string) *pc {
	p := &pc{name: name, e: e, home: filepath.Join(e.tmp, "home-"+name),
		game: filepath.Join(e.tmp, "pc-"+name, "World of Warcraft", "_forever_")}
	p.wtf = filepath.Join(p.game, "WTF")
	p.app = e.newApp(p.home)
	return p
}

func (e *env) makePC(name string, install, setup bool) *pc {
	p := e.pcAt(name)
	p.write("Forever.exe", "pretend game program")
	if install {
		p.installGame()
	}
	if setup {
		p.setup(core.Setup{NoAddon: true})
	}
	return p
}

// setup stores this PC's settings; empty fields get the usual test values.
func (p *pc) setup(in core.Setup) *core.Session {
	s, err := p.trySetup(in)
	if err != nil {
		p.e.t.Fatalf("setup of %s failed: %v", p.name, err)
	}
	return s
}

func (p *pc) trySetup(in core.Setup) (*core.Session, error) {
	if in.Wow == "" {
		in.Wow = p.game
	}
	if in.Storage == "" {
		in.Storage = "folder"
		in.Cloud = p.e.cloud
	}
	in.PCName = p.name
	s, _, err := p.app.SaveSetup(in)
	return s, err
}

func (p *pc) path(rel string) string { return filepath.Join(p.game, filepath.FromSlash(rel)) }

func (p *pc) write(rel, content string) string {
	path := p.path(rel)
	writeFile(p.e.t, path, content)
	return path
}

func (p *pc) read(rel string) string {
	data, err := os.ReadFile(p.path(rel))
	if err != nil {
		p.e.t.Fatalf("can't read %s on %s: %v", rel, p.name, err)
	}
	return string(data)
}

func (p *pc) exists(rel string) bool {
	_, err := os.Stat(p.path(rel))
	return err == nil
}

// installGame makes a pretend install with settings plus things SyncForever must never touch.
func (p *pc) installGame() {
	binary := make([]byte, 0, 256*40)
	for i := 0; i < 40; i++ {
		for b := 0; b < 256; b++ {
			binary = append(binary, byte(b))
		}
	}
	p.write("Wow.exe.txt", "pretend game program")
	p.write("Interface/AddOns/Bartender/Bartender.lua", "-- addon code "+p.name)
	p.write("Cache/ADB/enUS/data.bin", "\x00\x01cache")
	p.write("Screenshots/shot.jpg", "\xff\xd8jpeg")
	p.write("Logs/Client.log", "log")
	p.write("WTF/Config.wtf", configText(p.name))
	p.write(saved+"/Bartender.lua", fmt.Sprintf("BartenderDB = { pc = \"%s\" }\n", p.name))
	p.write(saved+"/Bartender.lua.bak", "old copy")
	p.write(account+"/bindings-cache.wtf", "bind W MOVEFORWARD\n")
	p.write(account+"/macros-cache.txt", "MACRO 1 \"Heal\"\n/cast Heal\nEND\n")
	p.write(account+"/Ragnar\u00f6s/Th\u00f6rgrim/SavedVariables/Details.lua", "DetailsDB = {}\n")
	p.write(account+"/Ragnar\u00f6s/Th\u00f6rgrim/layout-local.txt", "")
	p.write(saved+"/Binary.lua", string(binary))
}

// outsideSettings is everything in the game folder except the WTF settings folder.
// The full copies of WTF made before each restore are left out too.
func (p *pc) outsideSettings() map[string]string {
	return filter(tree(p.game), func(k string) bool {
		return !strings.HasPrefix(k, "WTF/") && !strings.HasPrefix(k, core.PreRestorePrefix)
	})
}

func (p *pc) run(command string, args ...core.Args) error {
	a := core.Args{NoLaunch: true}
	if len(args) > 0 {
		a = args[0]
		a.NoLaunch = true
	}
	return p.app.Run(command, a)
}

// ok runs a command that must succeed.
func (p *pc) ok(command string, args ...core.Args) {
	if err := p.run(command, args...); err != nil {
		p.e.t.Fatalf("%s on %s failed: %v", command, p.name, err)
	}
}

// refused runs a command that must stop with a message for the player.
func (p *pc) refused(command string, args ...core.Args) error {
	err := p.run(command, args...)
	if err == nil {
		p.e.t.Fatalf("%s on %s went ahead although it should have refused", command, p.name)
	}
	return err
}

func (p *pc) set(name, value string) { p.ok("set", core.Args{Option: name, Value: value}) }

func (p *pc) session() *core.Session {
	s, err := p.app.OpenSession(false)
	if err != nil {
		p.e.t.Fatalf("can't open %s: %v", p.name, err)
	}
	return s
}

func (e *env) snapshots() []string {
	matches, _ := filepath.Glob(filepath.Join(e.cloud, core.CloudSubdir, "snapshots", "*.zip"))
	sort.Strings(matches)
	return matches
}

func (e *env) snapshotFolder() string {
	folder := filepath.Join(e.cloud, core.CloudSubdir, "snapshots")
	os.MkdirAll(folder, 0o755)
	return folder
}

// ---------------------------------------------------------------- small helpers

func writeFile(t *T, path, content string) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("%v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("%v", err)
	}
}

// tree is every file under a folder with its exact content.
func tree(folder string) map[string]string {
	files := map[string]string{}
	filepath.WalkDir(folder, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(folder, path)
		data, _ := os.ReadFile(path)
		files[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	return files
}

func filter(files map[string]string, keep func(string) bool) map[string]string {
	out := map[string]string{}
	for k, v := range files {
		if keep(k) {
			out[k] = v
		}
	}
	return out
}

// withoutStatus is a file tree minus SyncForever's own status note, which it is allowed to write.
// withoutCopies leaves out the full copies of WTF made before each restore.
func withoutCopies(files map[string]string) map[string]string {
	return filter(files, func(k string) bool { return !strings.HasPrefix(k, core.PreRestorePrefix) })
}

func withoutStatus(files map[string]string) map[string]string {
	return filter(files, func(k string) bool { return !strings.HasSuffix(k, "SavedVariables/SyncForever.lua") })
}

func keys(files map[string]string) []string {
	list := make([]string, 0, len(files))
	for k := range files {
		list = append(list, k)
	}
	sort.Strings(list)
	return list
}

// same fails the check unless two file trees are identical, naming what differs.
func same(t *T, got, want map[string]string, what string) {
	if reflect.DeepEqual(got, want) {
		return
	}
	var diff []string
	for _, k := range keys(want) {
		if v, ok := got[k]; !ok {
			diff = append(diff, "missing "+k)
		} else if v != want[k] {
			diff = append(diff, "changed "+k)
		}
	}
	for _, k := range keys(got) {
		if _, ok := want[k]; !ok {
			diff = append(diff, "extra "+k)
		}
	}
	if len(diff) > 8 {
		diff = append(diff[:8], "...")
	}
	_, file, line, _ := runtime.Caller(1)
	t.failed = true
	t.messages = append(t.messages, fmt.Sprintf("%s:%d: %s: %s", filepath.Base(file), line, what, strings.Join(diff, "; ")))
	panic(stop{})
}

func differ(t *T, a, b map[string]string, what string) {
	if reflect.DeepEqual(a, b) {
		t.Fatalf("%s", what)
	}
}

func check(t *T, condition bool, format string, args ...any) {
	if !condition {
		_, file, line, _ := runtime.Caller(1)
		t.failed = true
		t.messages = append(t.messages, fmt.Sprintf("%s:%d: ", filepath.Base(file), line)+fmt.Sprintf(format, args...))
		panic(stop{})
	}
}

type entry struct{ name, data string }

func zipEntries(t *T, path string) []entry {
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("can't open %s: %v", path, err)
	}
	defer zr.Close()
	var list []entry
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("can't read %s in %s: %v", f.Name, path, err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatalf("%s in %s is damaged: %v", f.Name, path, err)
		}
		list = append(list, entry{f.Name, string(data)})
	}
	return list
}

func zipNames(t *T, path string) map[string]string {
	out := map[string]string{}
	for _, e := range zipEntries(t, path) {
		if e.name != core.ManifestName {
			out[e.name] = e.data
		}
	}
	return out
}

func writeZip(t *T, path string, entries []entry) {
	os.MkdirAll(filepath.Dir(path), 0o755)
	out, err := os.Create(path)
	if err != nil {
		t.Fatalf("%v", err)
	}
	zw := zip.NewWriter(out)
	for _, e := range entries {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Store})
		if err != nil {
			t.Fatalf("%v", err)
		}
		w.Write([]byte(e.data))
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("%v", err)
	}
	out.Close()
}

func moveDir(t *T, from, to string) {
	os.MkdirAll(filepath.Dir(to), 0o755)
	if err := os.Rename(from, to); err != nil {
		t.Fatalf("can't move %s: %v", from, err)
	}
}

func isSyncError(err error) bool {
	_, ok := err.(*core.SyncError)
	return ok
}

// configText is a Config.wtf with graphics, sound and per-PC lines all marked with the PC's name.
func configText(name string) string {
	return fmt.Sprintf("SET gxWindowedResolution \"%[1]s\"\nSET accountName \"ACC-%[1]s\"\n"+
		"SET Sound_MasterVolume \"%[1]s\"\nSET Sound_OutputDriverName \"Speakers %[1]s\"\n", name)
}

// cvar returns the value of one setting in a PC's Config.wtf, or "" if it isn't there.
func (p *pc) cvar(name string) string {
	for _, line := range strings.Split(p.read("WTF/Config.wtf"), "\n") {
		line = strings.TrimRight(line, "\r")
		prefix := "SET " + name + " \""
		if strings.HasPrefix(line, prefix) && strings.HasSuffix(line, "\"") {
			return line[len(prefix) : len(line)-1]
		}
	}
	return ""
}
