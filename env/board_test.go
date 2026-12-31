package env

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A website open in the user's browser shares the machine's trusted address;
// it must still not be able to run anything.
func TestEnvRefusesOtherWebsites(t *testing.T) {
	d := &Daemon{Name: "box", Authenticator: onTailnet("")}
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

func TestEnvProjects(t *testing.T) {
	home := t.TempDir()
	for _, p := range []string{"projects/web", "projects/.git", "projects/_old", "other"} {
		os.MkdirAll(filepath.Join(home, p), 0o755)
	}
	d := &Daemon{Name: "box", Folder: home}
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
}
