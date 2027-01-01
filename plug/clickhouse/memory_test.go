package clickhouse

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/v2/plug/files"
	axon "github.com/atakang7/axon/v2/runtime"
)

// Memories a machine could not bring over are used all the same, and brought
// over the next time.
func TestMemoryIsBroughtOverOnceTheDatabaseTakesIt(t *testing.T) {
	ctx, full, writes := context.Background(), true, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			return
		}
		if full {
			http.Error(w, "disk full", http.StatusInternalServerError)
			return
		}
		writes++
	}))
	t.Cleanup(srv.Close)
	settings := axon.DefaultSettings()
	settings.Records.ClickHouse = srv.URL
	settings.Memory.Use = "clickhouse"
	settings.Memory.Path = filepath.Join(t.TempDir(), "m.jsonl")
	old := axon.MemoryRecord{ID: "M1", Kind: "verdict", Scope: "global", Status: "active", Text: "Keep it simple"}
	if err := files.Memory(settings.Memory.Path).Write(ctx, old); err != nil {
		t.Fatal(err)
	}

	var said []string
	open := func() *axon.MemoryStore {
		m, err := axon.OpenMemoryPlug(settings, nil, func(text string) { said = append(said, text) })
		if err != nil {
			t.Fatal(err)
		}
		if m.Away() != nil || len(m.Records()) != 1 {
			t.Errorf("knows %+v, away: %v", m.Records(), m.Away())
		}
		return m
	}
	m := open()
	for range 2 {
		if _, err := m.Add(ctx, axon.MemoryRecord{Kind: "verdict", Text: "Ship small steps"}); !errors.As(err, new(axon.MemoryAway)) {
			t.Errorf("a refused memory gave %v", err)
		}
	}
	if m.Len() != 1 {
		t.Error("counts a memory that was not kept")
	}
	if len(said) != 1 {
		t.Errorf("said %q", said)
	}
	full = false
	open()
	if writes != 1 {
		t.Errorf("brought over %d times", writes)
	}
}
