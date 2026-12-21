package voice

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/netx"
	"github.com/atakang7/axon/v2/internal/node"
)

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
}

func TestFleetRegistryLocalAndRemoteAndFocus(t *testing.T) {
	dir := t.TempDir()
	local := &LocalStore{
		Dir:      dir,
		Machine:  "zperson",
		PIDAlive: func(int) bool { return true },
	}
	// Write a live local agent card.
	cardBytes, _ := json.Marshal(AgentCard{
		PID:   1234,
		Name:  "axon",
		Cwd:   `C:\projects\axon`,
		Role:  "core runtime",
		Topic: "refactor voice",
		State: "idle",
	})
	if err := WriteAtomic(filepath.Join(local.AgentsDir(), "1234.json"), cardBytes); err != nil {
		t.Fatal(err)
	}

	remote := &RemoteStore{
		Discovery: node.StaticDiscovery{Addrs: []string{"100.117.47.78:19336"}},
		HTTP: netx.NewClient(netx.Options{
			Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path == "/agents" {
					return jsonResp(http.StatusOK, `[{"id":"lab:9001","name":"video","machine":"lab","state":"working","role":"gpu render"}]`), nil
				}
				return jsonResp(http.StatusOK, `{"reply":"queued"}`), nil
			}),
		}),
	}

	reg := &FleetRegistry{Local: local, Remote: remote}
	cards := reg.Snapshot(context.Background())
	if len(cards) != 2 {
		t.Fatalf("got %d cards, want 2: %+v", len(cards), cards)
	}
	if c, ok := reg.Resolve(cards, "video"); !ok || c.Machine != "lab" {
		t.Fatalf("resolve video = (%+v, %v)", c, ok)
	}
	// Dispatch to local agent writes <pid>.in.json.
	localCard, _ := reg.Resolve(cards, "axon")
	if _, err := reg.Send(context.Background(), localCard, VoiceCommand{Type: CmdDispatch, Text: "run tests"}); err != nil {
		t.Fatalf("local Send: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(local.AgentsDir(), "1234.in.json"))
	if err != nil || !strings.Contains(string(raw), "run tests") {
		t.Fatalf("local inbox = (%q, %v)", string(raw), err)
	}
	// Sticky focus appears in prompt.
	reg.SetFocus(localCard.ID)
	if !strings.Contains(reg.FormatPrompt(cards), "[FOCUSED]") {
		t.Fatalf("expected [FOCUSED] in prompt:\n%s", reg.FormatPrompt(cards))
	}
}

func TestAssistantDispatchAndSpeakRetryFix(t *testing.T) {
	dir := t.TempDir()
	local := &LocalStore{Dir: dir, Machine: "zperson", PIDAlive: func(int) bool { return true }}
	cardBytes, _ := json.Marshal(AgentCard{PID: 42, Name: "axon", State: "idle"})
	_ = WriteAtomic(filepath.Join(local.AgentsDir(), "42.json"), cardBytes)

	var ttsAttempts atomic.Int32
	hc := netx.NewClient(netx.Options{
		Transport: rtFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.HasSuffix(r.URL.Path, "/chat/completions"):
				return jsonResp(http.StatusOK, `{"provider":"deepinfra","choices":[{"message":{"content":"{\"actions\":[{\"type\":\"dispatch\",\"target\":\"axon\",\"request\":\"run tests\"}],\"focus\":\"axon\",\"say\":\"[calm] Sent to axon.\"}"}}],"usage":{"completion_tokens":20,"cost":0.0001}}`), nil
			case strings.HasSuffix(r.URL.Path, "/audio/speech"):
				if ttsAttempts.Add(1) == 1 {
					return jsonResp(http.StatusBadGateway, "upstream blip"), nil
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("1234")),
					Header:     http.Header{},
				}, nil
			default:
				return jsonResp(http.StatusNotFound, "not found"), nil
			}
		}),
	})

	a := NewAssistant(Config{APIKey: "sk-test", DataDir: dir, HTTP: hc, SpeedRanking: true}, &FleetRegistry{Local: local})
	say, plan, err := a.HandleUtterance(context.Background(), "tell axon to run tests")
	if err != nil {
		t.Fatalf("HandleUtterance: %v", err)
	}
	if say != "[calm] Sent to axon." || len(plan.Actions) != 1 {
		t.Fatalf("say=%q plan=%+v", say, plan)
	}
	if a.Registry.Focus() != "zperson:42" {
		t.Fatalf("Focus = %q, want zperson:42", a.Registry.Focus())
	}

	// Verify SpeakStream actually retries on transient 502 before first byte.
	var pcm []byte
	if err := a.SpeakStream(context.Background(), "hello", func(b []byte) { pcm = append(pcm, b...) }); err != nil {
		t.Fatalf("SpeakStream retry failed: %v", err)
	}
	if ttsAttempts.Load() != 2 || string(pcm) != "1234" {
		t.Fatalf("attempts=%d pcm=%q, want 2 and 1234", ttsAttempts.Load(), string(pcm))
	}
}

func TestAlertQueueCoalescingAndUrgency(t *testing.T) {
	var q AlertQueue
	q.Push(VoiceEvent{Kind: "progress", Priority: PrioritySilent, AgentID: "a1", Summary: "ignored"})
	if q.Len() != 0 {
		t.Fatal("silent event must not be queued")
	}
	q.Push(VoiceEvent{Kind: "task_done", Priority: PriorityNormal, AgentID: "zperson:1", AgentName: "axon", Summary: "tests green"})
	q.Push(VoiceEvent{Kind: "needs_decision", Priority: PriorityUrgent, AgentID: "lab:2", AgentName: "lab", Summary: "restart docker?"})

	spoken, focus := q.DrainSpoken()
	if focus != "lab:2" {
		t.Fatalf("focus = %q, want lab:2", focus)
	}
	if !strings.Contains(spoken, "2 updates:") || !strings.Contains(spoken, "restart docker?") {
		t.Fatalf("spoken = %q", spoken)
	}
}

func TestSpeedBoardLimitsAndRanking(t *testing.T) {
	b := NewSpeedBoard("", 0.01, 2, 10)
	now := time.Now()
	if err := b.Allow(now); err != nil {
		t.Fatal(err)
	}
	if err := b.Allow(now); err != nil {
		t.Fatal(err)
	}
	if err := b.Allow(now); err == nil {
		t.Fatal("expected per-minute rate limit error")
	}
	b.Record("slow", 1.5, 20, 0.001, now)
	b.Record("fast", 0.2, 100, 0.001, now)
	top := b.TopProviders(2)
	if len(top) != 2 || top[0] != "fast" {
		t.Fatalf("TopProviders = %v, want [fast slow]", top)
	}
}
