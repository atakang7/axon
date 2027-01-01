package clickhouse

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/tracefile"
	axon "github.com/atakang7/axon/v2/runtime"
)

// A trace leaves this machine's folder only once the database has all of it.
func TestOnlyTracesTheDatabaseHasAreRemovedHere(t *testing.T) {
	for _, k := range []string{"HOME", "LOCALAPPDATA", "XDG_CACHE_HOME"} {
		t.Setenv(k, t.TempDir())
	}
	dir, err := tracefile.Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const span, event = `{"trace_id":"a","span_id":"b"}` + "\n", `{"kind":"turn"}` + "\n"
	old := time.Now().Add(-2 * localTraces)
	put := func(name, text string, sent int64) string {
		t.Helper()
		path := filepath.Join(dir, name+".jsonl")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if sent >= 0 {
			if err := noteSent(path, sent); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stays := []string{
		put("before-spans", event, -1),
		put("only-here", span, -1),
		put("half-sent", span+span, int64(len(span))),
	}
	goes := put("sent", span, int64(len(span)))

	store, err := openTraces(axon.TraceOpen{Tell: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, path := range stays {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("the only copy is gone: %v", err)
		}
	}
	if _, err := os.Stat(goes); !os.IsNotExist(err) {
		t.Errorf("%s is in the database and still here", goes)
	}
}
