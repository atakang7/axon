package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/internal/proctree"
	"github.com/atakang7/axon/v2/plug/tracefile"
	axon "github.com/atakang7/axon/v2/runtime"
)

// A key the settings hold, and two that only a tool's output shows.
var fakeSecrets = []string{
	"configured-key-8f2c61d09a", "sk-or-v1-" + strings.Repeat("3fa9", 16), "ghp_" + strings.Repeat("aB3x", 9),
}

const tracedAgent = `kind: agent
name: boss
instructions: You lead.
model: {use: fake, model: m1}
tools:
  bash:
storage:
  sessions: file
`

// newTraceEnv is an axon whose agent keeps traces as the yaml says, and whose
// model gives a job to a second agent, started by a command, when asked to
// "lead": that one reads a file full of secrets.
func newTraceEnv(t *testing.T, traces string) (*hosttest.Env, *fakeClickHouse) {
	t.Helper()
	e, db := hosttest.New(t), newFakeClickHouse(t)
	if runtime.GOOS != "windows" {
		t.Setenv("PATH", "/usr/bin:/bin")
	}
	e.WriteFile(t, filepath.Join(e.UserDir, "axon.yaml"), fmt.Sprintf(`providers:
  fake: {base_url: %s, api_key: %s, models: {m1: }}
retry: {max_attempts: 1}
records: {clickhouse: %s}
`, e.LLM.Srv.URL, fakeSecrets[0], db.srv.URL))
	e.WriteFile(t, filepath.Join(e.Work, "axon.yaml"), tracedAgent+traces)
	// One folder is one session, so the second agent works in its own.
	e.WriteFile(t, filepath.Join(e.Work, "second", "axon.yaml"), strings.Replace(tracedAgent, "boss", "helper", 1)+traces)
	e.WriteFile(t, filepath.Join(e.Work, "keys.txt"), strings.Join(fakeSecrets, "\n")+"\nTHE END\n")
	e.WriteFile(t, filepath.Join(e.Work, "second", "keys.txt"), strings.Join(fakeSecrets, "\n")+"\nTHE END\n")

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	second, read := fmt.Sprintf(`cd second && "%s" -prompt follow`, filepath.ToSlash(self)), "cat keys.txt"
	e.LLM.Script(func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		said, ran := string(raw), strings.Contains(string(raw), `"tool_call_id"`)
		bash := func(command string) []string {
			args, _ := json.Marshal(map[string]any{"command": command})
			return []string{hosttest.ToolChunk("c1", "bash", string(args)), costChunk(0.25)}
		}
		switch {
		case body["tools"] == nil:
			return []string{hosttest.TextChunk("a title"), costChunk(0.5)}
		case strings.Contains(said, "lead please") && !ran:
			return bash(second)
		case strings.Contains(said, "follow") && !ran:
			return bash(read)
		}
		return []string{hosttest.TextChunk("all done"), costChunk(0.125)}
	})
	return e, db
}

func costChunk(cost float64) string {
	return fmt.Sprintf(`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"cost":%g}}`, cost)
}

// runAxon runs axon once, as a command of its own.
func runAxon(t *testing.T, prompt string, env ...string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pids := t.TempDir()
	t.Cleanup(func() { waitGone(pids) })
	cmd := exec.Command(self, "-prompt", prompt)
	cmd.Env = append(append(os.Environ(), "AXON_TEST_PIDS="+pids), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("axon -prompt %q: %v\n%s", prompt, err, out)
	}
	return string(out)
}

// waitGone waits for every axon that left its number in pids, since what sends
// the traces outlives the agent.
func waitGone(pids string) {
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		files, _ := os.ReadDir(pids)
		if !slices.ContainsFunc(files, func(f os.DirEntry) bool {
			pid, _ := strconv.Atoi(f.Name())
			return proctree.PIDAlive(pid)
		}) {
			return
		}
	}
}

type tracedSpan struct {
	TraceID    string         `json:"trace_id"`
	SpanID     string         `json:"span_id"`
	ParentID   string         `json:"parent_span_id"`
	Name       string         `json:"name"`
	Attributes map[string]any `json:"attributes"`
	Error      string         `json:"error"`
}

// spans waits for n spans to reach the database.
func (f *fakeClickHouse) spans(t *testing.T, n int) map[string]tracedSpan {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		got := map[string]tracedSpan{}
		f.mu.Lock()
		for _, row := range f.files {
			if !strings.HasPrefix(row.Path, "traces/") {
				continue
			}
			var s tracedSpan
			if err := json.Unmarshal([]byte(row.Body), &s); err != nil {
				t.Errorf("%s: %v", row.Path, err)
			}
			got[s.SpanID] = s
		}
		f.mu.Unlock()
		if len(got) >= n {
			return got
		}
		if time.Now().After(end) {
			t.Fatalf("%d spans reached the database, want %d: %v", len(got), n, names(got))
		}
	}
}

func names(spans map[string]tracedSpan) (out []string) {
	for _, s := range spans {
		out = append(out, s.Name)
	}
	return out
}

func traceFiles(t *testing.T, e *hosttest.Env) []string {
	t.Helper()
	var found []string
	_ = filepath.WalkDir(e.Root, func(path string, _ os.DirEntry, _ error) error {
		if filepath.Base(filepath.Dir(path)) == "trace" {
			found = append(found, path)
		}
		return nil
	})
	return found
}

// One job that uses a tool and a second agent is one tree, and its model calls
// add up to its cost.
func TestAJobThroughTwoAgentsIsOneTrace(t *testing.T) {
	_, db := newTraceEnv(t, "  traces: clickhouse\n")
	out := runAxon(t, "lead please")

	// For each agent: a turn, two model calls, a tool call and a title.
	spans := db.spans(t, 10)
	traces, roots, cost := map[string]bool{}, 0, 0.0
	for _, s := range spans {
		traces[s.TraceID] = true
		if s.ParentID == "" {
			roots++
			if s.Name != "invoke_agent boss" {
				t.Errorf("the root is %q", s.Name)
			}
		} else if _, ok := spans[s.ParentID]; !ok {
			t.Errorf("%q has a parent nobody stored", s.Name)
		}
		c, _ := s.Attributes["axon.cost"].(float64)
		cost += c
	}
	if len(spans) != 10 || len(traces) != 1 || roots != 1 {
		t.Errorf("%d spans in %d traces with %d roots: %v", len(spans), len(traces), roots, names(spans))
	}
	if want := 2 * (0.25 + 0.125 + 0.5); math.Abs(cost-want) > 1e-9 {
		t.Errorf("the job cost %v, its model calls %v", want, cost)
	}

	// The maps and the eval scripts find the file by this line.
	_, path, ok := strings.Cut(out, "axon: trace: ")
	if !ok {
		t.Fatalf("axon didn't say where its trace is:\n%s", out)
	}
	path, _, _ = strings.Cut(path, "\n")
	f, err := tracefile.Open(strings.TrimSpace(path))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sum, err := axon.SummarizeTrace(f)
	if err != nil {
		t.Fatal(err)
	}
	if want := 0.25 + 0.125 + 0.5; sum.APICalls != 2 || sum.TotalCost != want || sum.Tools["bash"].Count != 1 {
		t.Errorf("axon stats tells %+v, want 2 calls, one bash and a cost of %v", sum, want)
	}
}

// What a tool shows of a secret stays out of every trace, here and there.
func TestSecretsNeverReachATrace(t *testing.T) {
	e, db := newTraceEnv(t, "  traces: clickhouse\n")
	runAxon(t, "follow")
	db.spans(t, 5)

	stored := map[string]string{}
	db.mu.Lock()
	for _, row := range db.files {
		if strings.HasPrefix(row.Path, "traces/") {
			stored[row.Path] = row.Body
		}
	}
	db.mu.Unlock()
	for _, path := range traceFiles(t, e) {
		b, _ := os.ReadFile(path)
		stored[path] = string(b)
	}
	read := false
	for where, body := range stored {
		read = read || strings.Contains(body, "THE END")
		for _, secret := range fakeSecrets {
			if strings.Contains(body, secret) {
				t.Errorf("%s holds %s", where, secret)
			}
		}
	}
	if !read {
		t.Error("no trace holds what the tool showed")
	}
}

// Without the line in axon.yaml nothing is written anywhere.
func TestNoTracesWithoutTheLine(t *testing.T) {
	e, db := newTraceEnv(t, "")
	out := runAxon(t, "follow")
	if !strings.Contains(out, "all done") {
		t.Errorf("the agent did not work:\n%s", out)
	}
	if files := traceFiles(t, e); len(files) > 0 || db.filesWritten("traces/") > 0 {
		t.Errorf("traces were written: %v, and %d rows", files, db.filesWritten("traces/"))
	}
}

// A database that is away costs an agent nothing, and gets everything once it
// is back.
func TestTracesWaitForTheDatabase(t *testing.T) {
	_, db := newTraceEnv(t, "  traces: clickhouse\n")
	db.turn(true)
	out := runAxon(t, "follow")
	if !strings.Contains(out, "all done") {
		t.Errorf("the agent did not work:\n%s", out)
	}
	db.turn(false)

	// The next agent sends what the last one could not, once that is silent.
	dir, err := tracefile.Dir()
	if err != nil {
		t.Fatal(err)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if len(left) != 1 {
		t.Fatalf("trace files: %v", left)
	}
	long := time.Now().Add(-time.Hour)
	if err := os.Chtimes(left[0], long, long); err != nil {
		t.Fatal(err)
	}
	w := openWindow(t, filepath.Join(filepath.Dir(dir), "data"))
	w.ready()
	db.spans(t, 5)
	w.close()
}
