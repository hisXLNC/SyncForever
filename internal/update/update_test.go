package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"v0.9.3", "v0.9.2", true}, {"v0.9.10", "v0.9.9", true}, {"v1.0.0", "v0.9.9", true},
		{"v0.9.2", "v0.9.2", false}, {"v0.9.1", "v0.9.2", false}, {"v0.9.3", "dev", false}, {"nightly", "v0.9.2", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

// fake serves a list of releases with one program download each.
func fake(t *testing.T, program []byte, sum string) *httptest.Server {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := AssetName("SyncForever.exe")
		switch r.URL.Path {
		case "/releases":
			release := func(tag string, withAsset bool) map[string]any {
				assets := []map[string]string{{"name": "SHA256SUMS.txt", "browser_download_url": server.URL + "/sums"}}
				if withAsset {
					assets = append(assets, map[string]string{"name": name, "browser_download_url": server.URL + "/program"})
				}
				return map[string]any{"tag_name": tag, "html_url": server.URL + "/" + tag, "assets": assets}
			}
			json.NewEncoder(w).Encode([]any{release("v0.9.5", false), release("v0.9.4", true),
				release("v0.9.1", true), map[string]any{"tag_name": "v9.0.0", "draft": true}})
		case "/sums":
			w.Write([]byte(sum + "  " + name + "\n0000  other-file\n"))
		case "/program":
			w.Write(program)
		default:
			http.NotFound(w, r)
		}
	}))
	API = server.URL + "/releases"
	return server
}

func TestCheckAndInstall(t *testing.T) {
	program := []byte("the new program")
	digest := sha256.Sum256(program)
	server := fake(t, program, hex.EncodeToString(digest[:]))
	defer server.Close()

	exe := filepath.Join(t.TempDir(), "SyncForever.exe")
	os.WriteFile(exe, []byte("the old program"), 0o755)

	if r, err := Check("dev", exe); err != nil || r != nil {
		t.Fatalf("a test build looked for updates: %v %v", r, err)
	}
	if r, err := Check("v0.9.4", exe); err != nil || r != nil {
		t.Fatalf("the newest version found an update: %v %v", r, err)
	}
	if r, pending, err := CheckAll("v0.9.4", exe); err != nil || r != nil || pending != "v0.9.5" {
		t.Fatalf("expected v0.9.5 to be reported as not ready yet, got %+v %q %v", r, pending, err)
	}
	if r, pending, err := CheckAll("v0.9.2", exe); err != nil || r == nil || r.Version != "v0.9.4" || pending != "v0.9.5" {
		t.Fatalf("expected v0.9.4 now and v0.9.5 not ready yet, got %+v %q %v", r, pending, err)
	}
	if !Numbered("v0.9.4") || Numbered("dev") {
		t.Fatal("Numbered can't tell a release from a test build")
	}
	r, err := Check("v0.9.2", exe)
	if err != nil || r == nil || r.Version != "v0.9.4" {
		t.Fatalf("expected v0.9.4 (v0.9.5 has no download yet, drafts don't count), got %+v %v", r, err)
	}
	if err := Install(r, exe); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(exe); string(data) != "the new program" {
		t.Fatalf("the program wasn't replaced: %q", data)
	}
	if data, _ := os.ReadFile(exe + ".old"); string(data) != "the old program" {
		t.Fatalf("the old program wasn't kept aside: %q", data)
	}
	Cleanup(exe)
	if _, err := os.Stat(exe + ".old"); !os.IsNotExist(err) {
		t.Fatal("the old program was left behind")
	}
}

func TestDamagedDownloadIsNotUsed(t *testing.T) {
	server := fake(t, []byte("tampered"), "deadbeef")
	defer server.Close()
	exe := filepath.Join(t.TempDir(), "SyncForever.exe")
	os.WriteFile(exe, []byte("the old program"), 0o755)
	r, err := Check("v0.9.2", exe)
	if err != nil || r == nil {
		t.Fatalf("no update found: %v", err)
	}
	if err := Install(r, exe); err == nil {
		t.Fatal("a download that doesn't match its checksum was installed")
	}
	if data, _ := os.ReadFile(exe); string(data) != "the old program" {
		t.Fatal("the program was changed")
	}
	if entries, _ := os.ReadDir(filepath.Dir(exe)); len(entries) != 1 {
		t.Fatalf("files were left behind: %v", entries)
	}
}
