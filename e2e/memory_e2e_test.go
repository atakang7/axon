package e2e

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/agents/coder/host/hosttest"
)

// meanings embeds a text by what it is about, so two sentences without a word
// in common still land beside each other.
func meanings(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Input any `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		text, v := strings.ToLower(fmt.Sprint(in.Input)), []float32{0, 0, 1}
		for i, about := range [][]string{{"friday", "weekend"}, {"tabs", "indent"}} {
			for _, w := range about {
				if strings.Contains(text, w) {
					v = []float32{0, 0, 0}
					v[i] = 1
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"index": 0, "embedding": v}}})
	}))
	t.Cleanup(srv.Close)
	return srv
}

const friday = "Never put anything live on a Friday"

// newMemoryEnv is an agent that has only a memory, kept in db.
func newMemoryEnv(t *testing.T) (*hosttest.Env, *fakeClickHouse) {
	t.Helper()
	e, db := hosttest.New(t), newFakeClickHouse(t)
	e.WriteFile(t, filepath.Join(e.UserDir, "axon.yaml"), fmt.Sprintf(`providers:
  fake: {base_url: %s, api_key: k, models: {m1: }}
  openrouter: {base_url: %s, api_key: k, models: {x: }}
retry: {max_attempts: 1}
records: {clickhouse: %s}
`, e.LLM.Srv.URL, meanings(t).URL+"/openrouter.ai/v1", db.srv.URL))
	e.WriteFile(t, filepath.Join(e.Work, "axon.yaml"), `kind: agent
name: rememberer
instructions: You remember.
model: {use: fake, model: m1}
tools:
  memory:
storage:
  memory: clickhouse
`)
	return e, db
}

// onMachine gives what runs next the local folders of another machine.
func onMachine(t *testing.T, e *hosttest.Env, name string) (data string) {
	t.Helper()
	root := filepath.Join(e.Root, name)
	t.Setenv("AXON_MEMORY", "")
	t.Setenv("LOCALAPPDATA", root)
	t.Setenv("HOME", root)
	return filepath.Join(root, "data")
}

// remembers makes the model keep the fact when it is told one, and otherwise
// answer; it returns every request the agent made.
func remembers(e *hosttest.Env) *[]string {
	var asked []string
	e.LLM.Script(func(_ int, body map[string]any) []string {
		b, _ := json.Marshal(body["messages"])
		if !strings.Contains(string(b), "You remember.") {
			return []string{hosttest.TextChunk("a title"), hosttest.UsageChunk(1, 1)}
		}
		asked = append(asked, string(b))
		if strings.Contains(string(b), "remember this") && !strings.Contains(string(b), `"tool_calls"`) {
			return []string{hosttest.ToolChunk("c1", "memory", `{"action":"add","kind":"verdict","text":"`+friday+`"}`), hosttest.UsageChunk(1, 1)}
		}
		return []string{hosttest.TextChunk("fine"), hosttest.UsageChunk(1, 1)}
	})
	return &asked
}

func TestMemoryIsTheSameOnEveryMachine(t *testing.T) {
	e, _ := newMemoryEnv(t)
	asked := remembers(e)

	pc := openWindow(t, onMachine(t, e, "pc"))
	pc.ready()
	pc.say("remember this")
	pc.close()

	laptop := openWindow(t, onMachine(t, e, "laptop"))
	laptop.ready()
	laptop.say("is the weekend coming, shall we ship")
	laptop.close()
	if last := (*asked)[len(*asked)-1]; !strings.Contains(last, friday) {
		t.Errorf("the laptop does not know what the pc was told; the model saw %s", last)
	}
}

func TestMemoryFromBeforeIsStillFound(t *testing.T) {
	e, db := newMemoryEnv(t)
	asked := remembers(e)

	data := onMachine(t, e, "pc")
	e.WriteFile(t, filepath.Join(e.Root, "pc", "axon", "memory.jsonl"),
		`{"id":"M1","scope":"global","kind":"rule","text":"Old spelling","source":"user","confidence":1,"status":"active","created_at":1,"v":[1,0,0]}
{"id":"M1","scope":"global","kind":"rule","text":"`+friday+`","source":"user","confidence":1,"status":"active","created_at":1,"v":[1,0,0]}
`)
	for _, m := range []string{"pc", "laptop"} {
		if m == "laptop" {
			data = onMachine(t, e, m)
		}
		w := openWindow(t, data)
		w.ready()
		w.say("is the weekend coming, shall we ship")
		w.close()
		if last := (*asked)[len(*asked)-1]; !strings.Contains(last, friday) {
			t.Errorf("the %s lost an old memory; the model saw %s", m, last)
		}
	}
	if n := db.filesWritten("memory/"); n != 1 {
		t.Errorf("an old memory was brought over %d times", n)
	}
}

func TestMemoryAwayIsSaidOnceAndWorkGoesOn(t *testing.T) {
	e, db := newMemoryEnv(t)
	asked := remembers(e)
	db.turn(true)

	w := openWindow(t, onMachine(t, e, "pc"))
	w.ready()
	w.say("remember this")
	w.say("carry on")
	w.close()
	if n := strings.Count(strings.Join(w.seen, "\n"), "Memory can't be reached"); n != 1 {
		t.Errorf("said %d times that memory is away; it showed:\n%s", n, strings.Join(w.seen, "\n"))
	}
	if last := (*asked)[len(*asked)-1]; strings.Contains(last, "remembered as") {
		t.Errorf("the model was told it is remembered: %s", last)
	}
}
