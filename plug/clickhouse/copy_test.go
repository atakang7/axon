package clickhouse

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	axon "github.com/atakang7/axon/v2/runtime"
)

func clickHouse(t *testing.T, answer func(query string, w http.ResponseWriter)) *copier {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer(r.URL.Query().Get("query"), w)
	}))
	t.Cleanup(srv.Close)
	var s axon.Settings
	s.Records.ClickHouse = srv.URL
	db, ok := database(s)
	if !ok {
		t.Fatal("no database")
	}
	return &copier{db: db}
}

func none() string { return "" }

func TestAPulledSessionIsPrivate(t *testing.T) {
	c := clickHouse(t, func(q string, w http.ResponseWriter) {
		if strings.HasPrefix(q, "SELECT splitByChar") {
			_, _ = io.WriteString(w, "abc\t1766000000000\t0\tabc\n")
		} else {
			_, _ = io.WriteString(w, `{"messages":[]}`)
		}
	})
	dir := t.TempDir()
	if err := c.pull(dir, none); err != nil {
		t.Fatalf("pull: %v", err)
	}
	fi, err := os.Stat(filepath.Join(dir, "abc.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
}

func TestPullUsesWatermarkAndCooldown(t *testing.T) {
	var queries []string
	c := clickHouse(t, func(q string, w http.ResponseWriter) {
		queries = append(queries, q)
		if strings.HasPrefix(q, "SELECT splitByChar") {
			if !strings.Contains(q, "collected_at >") {
				_, _ = io.WriteString(w, "abc\t1766000000000\t0\tabc\n")
			}
		} else {
			_, _ = io.WriteString(w, `{"messages":[]}`)
		}
	})
	dir := t.TempDir()
	// First pull downloads abc and writes watermark.
	if err := c.pull(dir, none); err != nil {
		t.Fatalf("first pull: %v", err)
	}
	if len(queries) != 2 {
		t.Fatalf("first pull queries = %d, want 2", len(queries))
	}
	// Immediate second pull within cooldown makes 0 ClickHouse queries.
	if err := c.pull(dir, none); err != nil {
		t.Fatalf("cooldown pull: %v", err)
	}
	if len(queries) != 2 {
		t.Fatalf("cooldown pull should not query ClickHouse, got %d", len(queries))
	}
	// After cooldown expires, query uses incremental collected_at > watermark.
	old := pullCooldown
	pullCooldown = 0
	defer func() { pullCooldown = old }()
	if err := c.pull(dir, none); err != nil {
		t.Fatalf("incremental pull: %v", err)
	}
	if len(queries) != 3 || !strings.Contains(queries[2], "collected_at >") {
		t.Fatalf("expected incremental watermark query, got %v", queries)
	}
}

// A lock kept alive by a running axon keeps its session; one that a crash left
// behind does not keep it from ever being updated again.
func TestOnlyALiveLockHoldsASession(t *testing.T) {
	path := filepath.Join(t.TempDir(), "abc.json")
	if err := os.WriteFile(path+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !held(path) {
		t.Fatal("a fresh lock was ignored")
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path+".lock", old, old); err != nil {
		t.Fatal(err)
	}
	if held(path) {
		t.Fatal("a lock from an hour ago still holds")
	}
}
