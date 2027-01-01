package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon/roster"
	"github.com/atakang7/axon/v2/internal/datadir"
)

// A worker started by the daemon takes messages while it works: each new one
// stops the one before it, and two turns never run at once.
func TestAWorkerTakesOneTurnAtATime(t *testing.T) {
	e := hosttest.New(t)
	texts := []string{"slow one", "slow two", "slow three", "the last one"}
	replies := make([]string, len(texts))
	for i := range replies {
		replies[i] = filepath.Join(t.TempDir(), "reply")
	}
	var early atomic.Int32
	e.LLM.Reply = func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		if body["tools"] == nil {
			return []string{hosttest.TextChunk("a name"), hosttest.UsageChunk(5, 5)}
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
		return []string{hosttest.TextChunk("done with it"), hosttest.UsageChunk(5, 5)}
	}
	d := startAxonEnv(t, e.Work)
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
	here := host.InboxPath(card.PID, ".json")
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if b, err := os.ReadFile(here); err == nil && strings.Contains(string(b), `"busy":false`) {
			break // it finished what it was started with
		}
		if time.Now().After(end) {
			t.Fatal("the worker never became free")
		}
	}

	store := roster.LocalStore{Dir: datadir.Voice()}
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
	e := hosttest.New(t)
	far := startAxonEnvAs(t, "far", e.Work)
	t.Setenv("AXON_ENVS", strings.TrimPrefix(far.url, "http://"))
	if code, out := far.call(t, "POST", "/v1/cards", `{"headline":"The shop is ready","project":"shop"}`); code != 200 {
		t.Fatalf("card on far: %d %s", code, out)
	}
	// Words said here reach the machine the result was made on. Finding others
	// is quick and its result is kept for a while, so a daemon that looked
	// while this PC was busy has to be started again.
	var code int
	var out string
	for range 5 {
		near := startAxonEnvAs(t, "near", e.Work)
		code, out = near.call(t, "POST", "/v1/feedback", `{"project":"shop","text":"bigger title"}`)
		if code == 200 {
			break
		}
	}
	if code != 200 || !strings.Contains(out, `"far"`) {
		t.Fatalf("words for far: %d %s", code, out)
	}
	if _, open := far.call(t, "GET", "/v1/cards?open=1", ""); strings.Contains(open, "The shop") {
		t.Fatalf("far still waits for an answer: %s", open)
	}
}
