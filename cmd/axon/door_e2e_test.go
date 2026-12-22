package main

import (
	"bufio"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A place to reach the user that Axon has never heard of needs three requests:
// ask, hear the news, and claim what it tells. This one is all of it.
func TestAnyProgramCanBeAPlaceToReachTheUser(t *testing.T) {
	e := newCLIEnv(t)
	e.llm.reply = func(_ int, body map[string]any) []string {
		msgs, _ := body["messages"].([]any)
		if last, _ := msgs[len(msgs)-1].(map[string]any); last["role"] == "tool" {
			return []string{textChunk("[softly] I'll tell you."), usageChunk(5, 5)}
		}
		return []string{toolChunk("t1", "fleet_agents", `{"action":"remind","seconds":2,"name":"pasta"}`), usageChunk(5, 5)}
	}
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_OPENROUTER_URL", e.llm.srv.URL)
	door := startAxonEnv(t, e.work).url + "/v1/feedback"

	post := func(path string, in any) (int, string) {
		b, _ := json.Marshal(in)
		resp, err := http.Post(door+path, "application/json", strings.NewReader(string(b)))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct{ Answer string }
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out.Answer
	}
	news, err := http.Get(door + "/news")
	if err != nil {
		t.Fatal(err)
	}
	defer news.Body.Close()
	late := time.AfterFunc(40*time.Second, func() { news.Body.Close() })
	defer late.Stop()

	if code, answer := post("/ask", map[string]string{"text": "tell me when the pasta is ready"}); code != 200 || answer != "I'll tell you." {
		t.Fatalf("%d %q", code, answer)
	}
	if code, _ := post("/ask", map[string]string{"text": " "}); code != http.StatusBadRequest {
		t.Errorf("nothing said: %d", code)
	}
	for lines := bufio.NewScanner(news.Body); lines.Scan(); {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		var n struct {
			ID   int64
			Line string
		}
		if json.Unmarshal([]byte(data), &n) != nil || !strings.Contains(n.Line, "pasta") {
			t.Fatalf("news %s", data)
		}
		if first, _ := post("/claim", n); first != http.StatusNoContent {
			t.Errorf("claim: %d", first)
		}
		if again, _ := post("/claim", n); again != http.StatusConflict {
			t.Errorf("told twice: %d", again)
		}
		return
	}
	t.Fatal("the pasta was never ready")
}
