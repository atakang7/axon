package voice

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

type stubWorker struct {
	pid       int
	mu        sync.Mutex
	noReason  bool
	mode      string
	prompts   []string
	cancelCur context.CancelFunc
	closed    bool
}

func (w *stubWorker) PID() int { return w.pid }
func (w *stubWorker) Step(ctx context.Context, prompt string, _ func(string)) (string, error) {
	sctx, cancel := context.WithCancel(ctx)
	w.mu.Lock()
	w.cancelCur = cancel
	w.prompts = append(w.prompts, prompt)
	w.mu.Unlock()
	defer cancel()
	select {
	case <-sctx.Done():
		return "", context.Canceled
	case <-time.After(20 * time.Millisecond):
		return "completed: " + prompt, nil
	}
}
func (w *stubWorker) Interrupt() bool {
	w.mu.Lock()
	c := w.cancelCur
	w.mu.Unlock()
	if c != nil {
		c()
		return true
	}
	return false
}
func (w *stubWorker) Configure(p control.ConfigPatch) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if p.NoReasoning != nil {
		w.noReason = *p.NoReasoning
	}
	if p.Mode != nil {
		w.mode = *p.Mode
	}
	return nil
}
func (w *stubWorker) Close() error {
	w.mu.Lock()
	w.closed = true
	w.mu.Unlock()
	w.Interrupt()
	return nil
}

type scriptedVoiceModel struct {
	fn func(ctx context.Context, msgs []ChatMessage, tools []ToolSpec) (ChatMessage, error)
}

func (m scriptedVoiceModel) Complete(ctx context.Context, msgs []ChatMessage, tools []ToolSpec) (ChatMessage, error) {
	return m.fn(ctx, msgs, tools)
}

func mkCall(id, name string, args map[string]any) ToolCall {
	b, _ := json.Marshal(args)
	var tc ToolCall
	tc.ID = id
	tc.Type = "function"
	tc.Function.Name = name
	tc.Function.Arguments = string(b)
	return tc
}

func TestE2E_VoiceToolCallingDiverseFlows(t *testing.T) {
	ctx := context.Background()
	failNextSpawn := false
	pid := 100
	mgr := control.NewManager("zperson", func(_ context.Context, spec control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		if failNextSpawn {
			return nil, errors.New("disk full")
		}
		pid++
		return &stubWorker{pid: pid, noReason: spec.NoReasoning, mode: spec.Mode}, nil
	})
	defer mgr.Stop(ctx, "all")

	prefs := VoicePrefs{}
	mem := LoadCompanionMemory(t.TempDir())
	driver := &ToolDriver{
		Control:   mgr,
		Memory:    mem,
		GetPrefs:  func() VoicePrefs { return prefs },
		SavePrefs: func(p VoicePrefs) { prefs = p },
	}

	// 1. Pure chat -> 0 tool calls, instant natural reply.
	driver.Model = scriptedVoiceModel{fn: func(_ context.Context, _ []ChatMessage, _ []ToolSpec) (ChatMessage, error) {
		return ChatMessage{Role: "assistant", Content: "[chuckles] Honestly? That sounds chaotic, I'm in."}, nil
	}}
	res, err := driver.Handle(ctx, "just hanging out tonight")
	if err != nil || len(res.ToolsUsed) != 0 || !strings.Contains(res.Spoken, "chaotic") {
		t.Fatalf("pure chat = (%+v, %v)", res, err)
	}

	// 2. Multi-tool chain: stop_agent(all) -> spawn_agent(no_reasoning=true, mode=agile) -> list_agents -> grounded reply.
	round := 0
	driver.Model = scriptedVoiceModel{fn: func(_ context.Context, msgs []ChatMessage, _ []ToolSpec) (ChatMessage, error) {
		round++
		switch round {
		case 1:
			return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{
				mkCall("c1", "stop_agent", map[string]any{"agent_id": "all"}),
				mkCall("c2", "spawn_agent", map[string]any{"name": "browser", "model": "default", "mode": "agile", "no_reasoning": true, "prompt": "open music"}),
			}}, nil
		case 2:
			return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{
				mkCall("c3", "list_agents", map[string]any{}),
			}}, nil
		default:
			lastTool := msgs[len(msgs)-1].Content
			if !strings.Contains(lastTool, `"no_reasoning":true`) {
				t.Errorf("expected verified no_reasoning=true in list_agents result, got %s", lastTool)
			}
			return ChatMessage{Role: "assistant", Content: "[calm] Wiped the old ones and spun up a clean agile worker."}, nil
		}
	}}
	res, err = driver.Handle(ctx, "kill everything and start a fresh agile agent with no reasoning")
	if err != nil || len(res.ToolsUsed) != 3 {
		t.Fatalf("multi-tool = (%+v, %v)", res, err)
	}
	list, _ := mgr.List(ctx)
	if len(list) != 1 || !list[0].NoReasoning || list[0].Mode != "agile" {
		t.Fatalf("live fleet after chain = %+v", list)
	}

	// 3. Live reconfigure + voice_prefs (mute + vibe).
	round = 0
	driver.Model = scriptedVoiceModel{fn: func(_ context.Context, _ []ChatMessage, _ []ToolSpec) (ChatMessage, error) {
		round++
		if round == 1 {
			return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{
				mkCall("c4", "configure_agent", map[string]any{"agent_id": "browser", "no_reasoning": false}),
				mkCall("c5", "voice_prefs", map[string]any{"mute": true, "style": "playful"}),
			}}, nil
		}
		return ChatMessage{Role: "assistant", Content: "[playful] Muted alerts and switched browser reasoning back on."}, nil
	}}
	res, err = driver.Handle(ctx, "turn notifications off, be playful, and re-enable reasoning on browser")
	if err != nil || !prefs.NotificationsMuted || prefs.Style != "playful" {
		t.Fatalf("prefs = %+v, err = %v", prefs, err)
	}

	// 4. Spawn failure -> tool returns real error -> voice reports failure honestly.
	failNextSpawn = true
	round = 0
	driver.Model = scriptedVoiceModel{fn: func(_ context.Context, msgs []ChatMessage, _ []ToolSpec) (ChatMessage, error) {
		round++
		if round == 1 {
			return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{
				mkCall("c6", "spawn_agent", map[string]any{"prompt": "build site"}),
			}}, nil
		}
		if !strings.Contains(msgs[len(msgs)-1].Content, "disk full") {
			t.Errorf("expected real spawn error in tool result, got %s", msgs[len(msgs)-1].Content)
		}
		return ChatMessage{Role: "assistant", Content: "[sighs] Couldn't start it — hit a disk full error."}, nil
	}}
	res, err = driver.Handle(ctx, "start another agent to build a site")
	if err != nil || !strings.Contains(res.Spoken, "disk full") {
		t.Fatalf("error reflection = (%+v, %v)", res, err)
	}
}
