package cli

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/env"
	"github.com/atakang7/axon/v2/voice/persona"
)

func TestDossierIsServedAndEdited(t *testing.T) {
	dir := t.TempDir()
	d := &env.Daemon{Name: "box", Folder: t.TempDir(), Dossier: dossierHandler(persona.LoadDossier(dir))}
	call := func(method, path, body string) (int, string) {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host, req.RemoteAddr = "localhost:19336", "127.0.0.1:5"
		rec := httptest.NewRecorder()
		d.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}

	// Voice has the same file open: neither side may undo the other.
	voice := persona.LoadDossier(dir)
	if code, body := call("PUT", "/v1/dossier", `{"category":"preferences","key":"music","value":"jazz"}`); code != 200 || !strings.Contains(body, "jazz") {
		t.Fatalf("put: %d %s", code, body)
	}
	voice.Upsert("preferences", "coffee", "black")
	if _, body := call("GET", "/v1/dossier", ""); !strings.Contains(body, "jazz") || !strings.Contains(body, "black") {
		t.Errorf("an edit was lost: %s", body)
	}
	voice.FormatPrompt()
	file := filepath.Join(dir, "profile.json")
	wrote, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	if code, body := call("DELETE", "/v1/dossier?category=preferences&key=music", ""); code != 200 || strings.Contains(body, "jazz") {
		t.Errorf("delete: %d %s", code, body)
	}
	// Two writes can land in one clock tick and leave the file with the same time.
	if err := os.Chtimes(file, wrote.ModTime(), wrote.ModTime()); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(voice.FormatPrompt(), "jazz") {
		t.Error("voice still knows a deleted fact")
	}
	if code, _ := call("DELETE", "/v1/dossier?category=preferences&key=music", ""); code != 404 {
		t.Errorf("deleting what is not there: %d", code)
	}
}
