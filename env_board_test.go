package axon

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/persona"
	"github.com/atakang7/axon/v2/internal/stream"
)

// A website open in the user's browser shares the machine's trusted address;
// it must still not be able to run anything.
func TestEnvRefusesOtherWebsites(t *testing.T) {
	d := &EnvDaemon{Name: "box"}
	for _, c := range []struct {
		host, origin, from string
		want               int
	}{
		{"127.0.0.1:19336", "", "127.0.0.1:5", 400},
		{"127.0.0.1:19336", "http://127.0.0.1:19336", "127.0.0.1:5", 400},
		{"localhost:19336", "http://localhost:19336", "[::1]:5", 400},
		{"100.64.0.2:19336", "http://100.64.0.2:19336", "100.64.0.9:5", 400},
		{"127.0.0.1:19336", "https://evil.example", "127.0.0.1:5", 403},
		{"127.0.0.1:19336", "http://localhost:3000", "127.0.0.1:5", 403},
		{"127.0.0.1:19336", "null", "127.0.0.1:5", 403},
		{"evil.example:19336", "http://evil.example:19336", "127.0.0.1:5", 403},
		{"evil.example:19336", "", "127.0.0.1:5", 403},
	} {
		req := httptest.NewRequest("POST", "/exec", strings.NewReader("{}"))
		req.Host, req.RemoteAddr = c.host, c.from
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		rec := httptest.NewRecorder()
		d.Handler().ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("host %s origin %q: %d, want %d", c.host, c.origin, rec.Code, c.want)
		}
	}
}

func TestEnvProjectsAndDossier(t *testing.T) {
	home := t.TempDir()
	for _, p := range []string{"projects/web", "projects/.git", "projects/_old", "other"} {
		os.MkdirAll(filepath.Join(home, p), 0o755)
	}
	dir := t.TempDir()
	d := &EnvDaemon{Name: "box", Folder: home, Dossier: persona.LoadDossier(stream.Open(filepath.Join(dir, "stream")), dir)}
	call := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host, req.RemoteAddr = "localhost:19336", "127.0.0.1:5"
		rec := httptest.NewRecorder()
		d.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	if _, body := call("GET", "/v1/projects", ""); !strings.Contains(body, `"web"`) || strings.Contains(body, "_old") || strings.Contains(body, ".git") || strings.Contains(body, "other") {
		t.Errorf("projects: %s", body)
	}
	// What the companion says about a project comes from here too.
	web := filepath.Join(home, "projects", "web")
	os.MkdirAll(filepath.Join(web, ".git"), 0o755)
	os.WriteFile(filepath.Join(web, ".git", "HEAD"), []byte("ref: refs/heads/dark\n"), 0o644)
	os.WriteFile(filepath.Join(web, "go.mod"), []byte("module web\n"), 0o644)
	if p := d.projects(); len(p) != 1 || p[0].Branch != "dark" || len(p[0].Stack) != 1 || p[0].Stack[0] != "go" || p[0].Updated.IsZero() {
		t.Errorf("projects: %+v", p)
	}

	// Voice has the same file open: neither side may undo the other.
	voice := persona.LoadDossier(stream.Open(filepath.Join(dir, "stream")), dir)
	if code, body := call("PUT", "/v1/dossier", `{"category":"preferences","key":"music","value":"jazz"}`); code != 200 || !strings.Contains(body, "jazz") {
		t.Fatalf("put: %d %s", code, body)
	}
	voice.Upsert("preferences", "coffee", "black")
	if _, body := call("GET", "/v1/dossier", ""); !strings.Contains(body, "jazz") || !strings.Contains(body, "black") {
		t.Errorf("an edit was lost: %s", body)
	}
	if code, body := call("DELETE", "/v1/dossier?category=preferences&key=music", ""); code != 200 || strings.Contains(body, "jazz") {
		t.Errorf("delete: %d %s", code, body)
	}
	if strings.Contains(voice.FormatPrompt(), "jazz") {
		t.Error("voice still knows a deleted fact")
	}
}
