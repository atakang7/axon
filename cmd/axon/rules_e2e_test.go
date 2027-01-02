package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	daemoncli "github.com/atakang7/axon/v2/daemon/cli"
)

// One rule book holds for an agent in any window: never is refused without a
// word, free just runs, ask waits for a person, and every decision is kept.
func TestOneRuleBookForEveryAgent(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is not installed")
	}
	path := filepath.Dir(bash)
	if runtime.GOOS != "windows" {
		path += ":/usr/bin:/bin"
	}
	e := hosttest.New(t)
	t.Setenv("PATH", path)
	calls := []string{"echo ok-free", "echo ok-free && rm precious.txt", "touch asked.txt", "touch refused.txt"}
	e.LLM.Script(func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		for i, c := range calls {
			id := "call-" + string(rune('a'+i))
			if body["tools"] != nil && !strings.Contains(string(raw), `"tool_call_id":"`+id+`"`) {
				args, _ := json.Marshal(map[string]string{"command": c})
				return []string{hosttest.ToolChunk(id, "bash", string(args)), hosttest.UsageChunk(5, 5)}
			}
		}
		return []string{hosttest.TextChunk("all tried"), hosttest.UsageChunk(5, 5)}
	})
	precious := filepath.Join(e.Work, "precious.txt")
	if err := os.WriteFile(precious, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := startAxonEnvAs(t, "here", e.Work)
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(d.url, "https://"))
	t.Setenv("AXON_ENV_NAME", "here")
	for rule, say := range map[string]string{"execute(rm *)": "never", "execute(echo *)": "free", "execute(touch *)": "ask"} {
		if err := daemoncli.Main([]string{"allow", rule, say}); err != nil {
			t.Fatal(err)
		}
	}

	window, _ := windowHere(t, e.Work, d.pids)
	defer window.Hangup()
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	var opened acp.Opened
	if err := window.Call(ctx, acp.MethodNew, acp.Open{Cwd: e.Work, MCPServers: []acp.MCPServer{}}, &opened); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- window.Call(ctx, acp.MethodPrompt, acp.Prompt{SessionID: opened.SessionID, Prompt: []acp.Block{acp.Text("try")}}, nil)
	}()
	seen := map[string]bool{}
	for _, say := range []string{"always", "no"} { // a yes for touch asked.txt is none for the next file
		id := ""
		for id == "" {
			if ctx.Err() != nil {
				t.Fatalf("no question to answer %q", say)
			}
			time.Sleep(20 * time.Millisecond)
			for _, q := range openQuestions(t, d.url) {
				if !seen[q] {
					id = q
				}
			}
		}
		seen[id] = true
		if err := daemoncli.Main([]string{"allow", id, say}); err != nil {
			t.Fatal(err)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]bool{"precious.txt": true, "asked.txt": true, "refused.txt": false} {
		if _, err := os.Stat(filepath.Join(e.Work, file)); (err == nil) != want {
			t.Errorf("%s: there is %v, want %v", file, err == nil, want)
		}
	}
	if len(seen) != 2 {
		t.Errorf("asked %d times", len(seen))
	}
	book, _ := filepath.Glob(filepath.Join(e.UserDir, "env-state", "decisions.jsonl"))
	if len(book) != 1 {
		t.Fatalf("no record of the decisions in %s", e.UserDir)
	}
	raw, _ := os.ReadFile(book[0])
	if got := strings.Count(string(raw), "\n"); got != 4 {
		t.Errorf("%d decisions kept, want 4:\n%s", got, raw)
	}
}

func openQuestions(t *testing.T, url string) (ids []string) {
	t.Helper()
	res, err := daemonRoad(t).Get(url + "/v1/relay/questions")
	if err != nil || res.StatusCode != http.StatusOK {
		t.Fatalf("questions: %v %v", res, err)
	}
	defer res.Body.Close()
	var open []home.Event
	if err := json.NewDecoder(res.Body).Decode(&open); err != nil {
		t.Fatal(err)
	}
	for _, q := range open {
		ids = append(ids, q.QuestionID)
	}
	return ids
}
