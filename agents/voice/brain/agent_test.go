package brain

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/agents/voice/desk"
	"github.com/atakang7/axon/v2/agents/voice/tools"
	axon "github.com/atakang7/axon/v2/runtime"
)

// seen is a model that answers "ok" and keeps what it was asked.
type seen struct {
	msgs  []ChatMessage
	tools []ToolSpec
}

func (s *seen) StreamComplete(_ context.Context, msgs []ChatMessage, tools []ToolSpec, say func(string)) (ChatMessage, error) {
	s.msgs, s.tools = msgs, tools
	say("Sure, done.")
	return ChatMessage{Role: "assistant", Content: "Sure, done."}, nil
}

func (s *seen) names() []string {
	var out []string
	for _, t := range s.tools {
		out = append(out, t.Function.Name)
	}
	slices.Sort(out)
	return out
}

func ask(t *testing.T, b *Brain) *seen {
	t.Helper()
	model := &seen{}
	b.Model, b.Desk, b.Fleet = model, &desk.Toolset{}, &tools.Coordinator{}
	if res, err := b.HandleStream(context.Background(), "hello there", func(string) {}, nil); err != nil || res.Spoken != "Sure, done." {
		t.Fatalf("%+v, %v", res, err)
	}
	return model
}

func agentFile(t *testing.T, yaml string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "axon.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "me.md"), []byte("You are a pirate."), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The model is told what the agent's folder says and what Voice remembers, and
// nothing of the runtime's own.
func TestTheBuiltInAgentIsWhatTheModelSees(t *testing.T) {
	got := ask(t, &Brain{GetPrefs: func() VoicePrefs { return VoicePrefs{Style: "playful"} }})
	want := strings.TrimSpace(DefaultAgent().Instructions) + "\n- Pinned vibe: playful\n\nNotifications: on\n"
	if len(got.msgs) != 2 || got.msgs[0].Content != want || got.msgs[1].Content != "hello there" {
		t.Errorf("the model saw %+v", got.msgs)
	}
	offers := Offers()
	slices.Sort(offers)
	if !slices.Equal(got.names(), offers) {
		t.Errorf("tools %v, Voice offers %v", got.names(), offers)
	}
}

func TestAPickedAgentTakesTheWindow(t *testing.T) {
	m, err := LoadAgent(agentFile(t, "kind: agent\nname: pirate\nversion: 1\ninstructions: me.md\ntools:\n  web_lookup:\n  pc_apps: off\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := ask(t, &Brain{Agent: func() *axon.Manifest { return m }})
	if !strings.HasPrefix(got.msgs[0].Content, "You are a pirate.") || !slices.Equal(got.names(), []string{"web_lookup"}) {
		t.Errorf("saw %q with %v", got.msgs[0].Content, got.names())
	}
}

func TestVoiceRefusesAnAgentThatCouldWrite(t *testing.T) {
	for _, tool := range []string{"shell", "write", "brother", "nonsense"} {
		_, err := LoadAgent(agentFile(t, "kind: agent\nname: x\nversion: 1\ninstructions: me.md\ntools:\n  "+tool+":\n"))
		if err == nil || !strings.Contains(err.Error(), tool) {
			t.Errorf("%s: %v", tool, err)
		}
	}
}

type alwaysToolModel struct {
	calls int
	notes []string
}

func (m *alwaysToolModel) StreamComplete(_ context.Context, msgs []ChatMessage, _ []ToolSpec, _ func(string)) (ChatMessage, error) {
	m.calls++
	if len(msgs) > 0 {
		m.notes = append(m.notes, msgs[len(msgs)-1].Content)
	}
	tc := ToolCall{ID: "tc", Type: "function"}
	tc.Function.Name = "voice_prefs"
	tc.Function.Arguments = `{}`
	return ChatMessage{Role: "assistant", Content: "", ToolCalls: []ToolCall{tc}}, nil
}

// Reproduces the silent-turn bug when Voice hits max_iterations with tool calls:
// the user must still hear a spoken reply and Memory must record it.
func TestVoiceSpeaksWhenStepLimitReached(t *testing.T) {
	mdl := &alwaysToolModel{}
	var streamed strings.Builder
	mem := &CompanionMemory{}
	b := &Brain{
		Model:  mdl,
		Memory: mem,
		Desk:   &desk.Toolset{},
		Fleet:  &tools.Coordinator{},
	}
	res, err := b.HandleStream(context.Background(), "open music", func(d string) { streamed.WriteString(d) }, nil)
	if err != nil {
		t.Fatalf("HandleStream: %v", err)
	}
	if strings.TrimSpace(res.Spoken) == "" {
		t.Fatalf("Voice went silent at step limit (res.Spoken is empty, streamed=%q)", streamed.String())
	}
	if strings.TrimSpace(streamed.String()) == "" {
		t.Fatalf("nothing was streamed to TTS at step limit (res.Spoken=%q)", res.Spoken)
	}
}

func TestVoiceInstructionsAreDelegationFocused(t *testing.T) {
	inst := DefaultAgent().Instructions
	for _, want := range []string{"delegation engine", "NOT the worker", "NEVER explain"} {
		if !strings.Contains(inst, want) {
			t.Errorf("voice.md missing %q", want)
		}
	}
	for _, banned := range []string{"DO FAST TASKS YOURSELF", "your own hands and eyes"} {
		if strings.Contains(inst, banned) {
			t.Errorf("voice.md still contains %q", banned)
		}
	}
}
