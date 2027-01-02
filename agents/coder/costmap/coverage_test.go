package costmap

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestParseMissingFileAndReadError(t *testing.T) {
	if _, err := Parse(filepath.Join(t.TempDir(), "nope.jsonl")); err == nil {
		t.Error("missing trace must fail")
	}
	if _, err := read("x", iotest.ErrReader(errors.New("boom"))); err == nil {
		t.Error("reader error must surface")
	}
}

func TestReadSkipsNoiseAndNilPayloads(t *testing.T) {
	run, err := read("x", strings.NewReader(strings.Join([]string{
		`not json at all`,
		`{"kind": broken`,
		`{"kind":"tool_result","turn":1}`,
		`{"kind":"usage","turn":1}`,
		`{"kind":"run"}`,
		`{"kind":"tool_result","turn":1,"tool":{"id":"z","name":"grep","result":"hit\nmore"}}`,
	}, "\n")))
	if err != nil {
		t.Fatal(err)
	}
	if len(run.Turns) != 1 || run.Turns[0].Causes[0].Preview != "hit" {
		t.Errorf("turns = %+v", run.Turns)
	}
}

func TestClusterKeyShapes(t *testing.T) {
	raw := func(m map[string]any) json.RawMessage { b, _ := json.Marshal(m); return b }
	cases := []struct {
		tool string
		args json.RawMessage
		want string
	}{
		{"grep", raw(map[string]any{"pattern": "foo"}), "grep /foo/"},
		{"search", raw(map[string]any{"query": "bar"}), "search /bar/"},
		{"fetch", raw(map[string]any{"url": "http://x"}), "fetch http://x"},
		{"read", raw(map[string]any{"path": 3}), "read"},
		{"bash", raw(map[string]any{"command": "   "}), "sh (empty)"},
		{"bash", raw(map[string]any{"command": "go"}), "sh go"},
		{"noop", nil, "noop"},
	}
	for _, c := range cases {
		if got := clusterKey(c.tool, c.args); got != c.want {
			t.Errorf("clusterKey(%s, %s) = %q, want %q", c.tool, c.args, got, c.want)
		}
	}
}

func TestPathAndTextHelpers(t *testing.T) {
	long := strings.Repeat("d", 40) + "/f.go"
	if got := trimPath(long); !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "/f.go") {
		t.Errorf("trimPath long = %q", got)
	}
	if got := trimPath("plain"); got != "plain" {
		t.Errorf("trimPath plain = %q", got)
	}
	if got := truncate(strings.Repeat("é", 10), 5); got != "éééé…" {
		t.Errorf("truncate must cut on runes: %q", got)
	}
	if orDefault("", "d") != "d" || orDefault("v", "d") != "v" {
		t.Error("orDefault")
	}
	if displayPath("noslash") != "noslash" {
		t.Error("displayPath")
	}
	for ms, want := range map[int64]string{0: "0s", 5: "5ms", 1500: "1.5s"} {
		if dur(ms) != want {
			t.Errorf("dur(%d) = %q", ms, dur(ms))
		}
	}
}

func TestTopCausesAndToolsAreCapped(t *testing.T) {
	var raw []rawCause
	for i := 0; i < 8; i++ {
		k := string(rune('a' + i))
		raw = append(raw, rawCause{kind: "tool_result", tool: k, key: k, bytes: i})
	}
	if got := topCauses(raw, 3); len(got) != 3 || got[0].Bytes != 7 {
		t.Errorf("topCauses = %+v", got)
	}
	run := &Run{Turns: []Turn{{Turn: 1, toolAccum: raw}}}
	markHeavies(run)
	if len(run.TopTools) != 5 || len(run.TopCauses) != 5 {
		t.Errorf("caps = %d tools %d causes", len(run.TopTools), len(run.TopCauses))
	}
}

func setCacheDir(t *testing.T, dir string) {
	t.Helper()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("LocalAppData", dir)
	case "darwin":
		t.Setenv("HOME", dir)
	default:
		t.Setenv("XDG_CACHE_HOME", dir)
		t.Setenv("HOME", dir) // where it looks next
	}
}

func TestDefaultPathPicksNewestTrace(t *testing.T) {
	root := t.TempDir()
	setCacheDir(t, root)
	if DefaultPath() != "" {
		t.Error("no trace dir means no path")
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cache, "axon", "trace")
	if err := os.MkdirAll(filepath.Join(dir, "sub.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	old, newer := filepath.Join(dir, "a.jsonl"), filepath.Join(dir, "b.jsonl")
	for _, p := range []string{old, newer, filepath.Join(dir, "notes.txt")} {
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	_ = os.Chtimes(old, now.Add(-time.Hour), now.Add(-time.Hour))
	_ = os.Chtimes(newer, now, now)
	if got := DefaultPath(); got != newer {
		t.Errorf("DefaultPath = %q, want %q", got, newer)
	}

	setCacheDir(t, "")
	if runtime.GOOS != "darwin" && DefaultPath() != "" {
		t.Error("no cache dir means no path")
	}
}

func TestRunStringListsHeaviest(t *testing.T) {
	r := &Run{Trace: filepath.Join("a", "t.jsonl"), Heaviest: []int{2},
		TopCauses: []Cause{{Key: "read x", Bytes: 2048, Count: 2}}}
	s := r.String()
	if !strings.Contains(s, "heaviest turns: [2]") || !strings.Contains(s, "2.0KB") || !strings.HasPrefix(s, "t.jsonl") {
		t.Errorf("String = %q", s)
	}
}
