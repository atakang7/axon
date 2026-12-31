package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/env/roster"
	"github.com/atakang7/axon/v2/voice"
)

// A worker started by the daemon takes messages while it works: each new one
// stops the one before it, and two turns never run at once.
func TestAWorkerTakesOneTurnAtATime(t *testing.T) {
	e := newCLIEnv(t)
	texts := []string{"slow one", "slow two", "slow three", "the last one"}
	replies := make([]string, len(texts))
	for i := range replies {
		replies[i] = filepath.Join(t.TempDir(), "reply")
	}
	var early atomic.Int32
	e.llm.reply = func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		if body["tools"] == nil {
			return []string{textChunk("a name"), usageChunk(5, 5)}
		}
		for i := len(texts) - 1; i >= 0; i-- {
			if !strings.Contains(string(raw), texts[i]) {
				continue
			}
			// The turn before has ended once its answer is written.
			if i > 0 {
				if _, err := os.Stat(replies[i-1]); err != nil {
					early.Add(1)
				}
			}
			if i < len(texts)-1 {
				time.Sleep(400 * time.Millisecond)
			}
			break
		}
		return []string{textChunk("done with it"), usageChunk(5, 5)}
	}
	d := startAxonEnv(t, e.work)
	code, out := d.call(t, "POST", "/agents/spawn", `{"prompt":"quick start","fresh":true}`)
	var card roster.AgentCard
	if code != 200 || json.Unmarshal([]byte(out), &card) != nil || card.PID == 0 {
		t.Fatalf("spawn: %d %s", code, out)
	}
	t.Cleanup(func() {
		if p, err := os.FindProcess(card.PID); err == nil {
			_ = p.Kill()
		}
	})
	here := voice.Path(card.PID, ".json")
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if b, err := os.ReadFile(here); err == nil && strings.Contains(string(b), `"busy":false`) {
			break // it finished what it was started with
		}
		if time.Now().After(end) {
			t.Fatal("the worker never became free")
		}
	}

	store := roster.LocalStore{Dir: voice.Dir()}
	for i, text := range texts {
		if _, err := store.Send(context.Background(), card, roster.VoiceCommand{Text: text, Reply: replies[i]}); err != nil {
			t.Fatal(err)
		}
	}
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(replies[3]); err == nil {
			if string(b) != "done with it" {
				t.Fatalf("the last answer is %q", b)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatal("the last message was never answered")
		}
	}
	for i, r := range replies {
		if _, err := os.Stat(r); err != nil {
			t.Errorf("message %d was lost", i+1)
		}
	}
	if n := early.Load(); n > 0 {
		t.Errorf("%d turns began before the last one ended", n)
	}
}

// Two computers: one shows the other's agents, steers them, and opens a page
// that only the other one serves.
func TestTwoDaemonsWorkAsOne(t *testing.T) {
	e := newCLIEnv(t)
	far := startAxonEnvAs(t, "far", e.work)
	t.Setenv("AXON_ENVS", strings.TrimPrefix(far.url, "http://"))
	near := startAxonEnvAs(t, "near", e.work)
	// Finding others is quick and its result is kept for a while, so a daemon
	// that looked while this PC was busy has to be started again.
	for tries := 0; tries < 5; tries++ {
		if _, peers := near.call(t, "GET", "/v1/peers", ""); strings.Contains(peers, `"far"`) {
			break
		}
		near = startAxonEnvAs(t, "near", e.work)
	}

	code, out := near.call(t, "POST", "/v1/peer/far/agents/spawn", `{"name":"helper","initial_prompt":"say ok"}`)
	if code != 200 || !strings.Contains(out, "helper") {
		t.Fatalf("spawn on far: %d %s", code, out)
	}
	if list := near.agents(t); len(list) != 0 {
		t.Fatalf("it started here: %+v", list)
	}
	if list := far.agents(t); len(list) != 1 || list[0].Name != "helper" {
		t.Fatalf("far has %+v", list)
	}
	if _, out := near.call(t, "GET", "/v1/mesh/overview", ""); !strings.Contains(out, "helper") || !strings.Contains(out, `"far"`) {
		t.Fatalf("overview: %s", out)
	}

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "page %s", r.URL.Path) }))
	defer page.Close()
	u, _ := url.Parse(page.URL)
	if code, out := near.call(t, "GET", "/v1/proxy/far/"+u.Port()+"/a/b", ""); code != 200 || out != "page /a/b" {
		t.Fatalf("proxy: %d %s", code, out)
	}
	if code, _ := near.call(t, "GET", "/v1/proxy/nowhere/"+u.Port()+"/", ""); code != 404 {
		t.Fatalf("proxy to nowhere: %d", code)
	}
}
