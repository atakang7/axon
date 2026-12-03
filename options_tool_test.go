package axon

import (
	"context"
	"os"
	"strings"
	"testing"
)

type optWS struct{ dir string }

func (w optWS) Dir() string                  { return w.dir }
func (w optWS) ResolvePath(p string) string  { return p }
func (w optWS) RecordEdit(path, before string) {}

func TestShowOptionsAndLock(t *testing.T) {
	ws := optWS{t.TempDir()}
	t.Setenv("HOME", ws.dir)
	t.Setenv("USERPROFILE", ws.dir)
	show, lock := ShowOptionsTool(ws), LockDirectionTool(ws)
	run := func(tl Tool, js string) (string, error) { return tl.Fn(context.Background(), []byte(js)) }

	if _, err := run(show, `{"goal":"home","question":"q","options":[{"title":"a","why":"w","preview":"x","recommended":true}]}`); err == nil {
		t.Fatal("one option accepted")
	}
	if _, err := run(show, `{"goal":"home","question":"q","options":[{"title":"a","why":"w","preview":"same","recommended":true},{"title":"b","why":"w","preview":"Same"}]}`); err == nil {
		t.Fatal("duplicate previews accepted")
	}
	if _, err := run(show, `{"goal":"home","question":"q","options":[{"title":"a","why":"w","preview":"x"},{"title":"b","why":"w","preview":"y"}]}`); err == nil {
		t.Fatal("no recommended accepted")
	}
	out, err := run(show, `{"goal":"Home page","question":"Which look?","options":[{"title":"Journal","why":"w","preview":"<div>j</div>","recommended":true},{"title":"Cards","why":"w","preview":"plain text sample"}]}`)
	if err != nil || !strings.Contains(out, "A) Journal (recommended)") || !strings.Contains(out, "END YOUR TURN") {
		t.Fatalf("show: %v %s", err, out)
	}
	if _, err := run(lock, `{"goal":"home  PAGE","choice":"A","spec":"journal page","taste":"likes paper textures"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := run(show, `{"goal":"Home page","question":"q","options":[{"title":"a","why":"w","preview":"x","recommended":true},{"title":"b","why":"w","preview":"y"}]}`); err == nil || !strings.Contains(err.Error(), "journal page") {
		t.Fatalf("locked goal not refused: %v", err)
	}
	if !strings.Contains(ShowOptionsTool(ws).Description, "likes paper textures") {
		t.Fatal("prefs not fed back")
	}
	if _, err := os.Stat(lockPath(ws)); err != nil {
		t.Fatal(err)
	}
}
