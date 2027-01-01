package brain

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/voice/desk"
	"github.com/atakang7/axon/v2/voice/tools"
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
