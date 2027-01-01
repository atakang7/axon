package voice

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/v2/voice/brain"
)

// Picking an agent changes who answers and with which model, and survives the
// other settings being saved.
func TestYouPickTheAgentBehindVoice(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "axon.yaml")
	write := func(tools string) {
		t.Helper()
		yaml := "kind: agent\nname: pirate\nversion: 1\ninstructions: me.md\nmodel:\n  use: openrouter\n  model: some/other\n  temperature: 0.1\ntools:\n  " + tools + ":\n"
		if os.WriteFile(path, []byte(yaml), 0o600) != nil || os.WriteFile(filepath.Join(dir, "me.md"), []byte("Arr."), 0o600) != nil {
			t.Fatal("cannot write the agent")
		}
	}
	t.Cleanup(func() { _ = pickAgent("default") })

	write("web_lookup")
	if err := Run([]string{"-agent", path}); err != nil {
		t.Fatal(err)
	}
	j := &voiceHub{}
	b, _, _ := j.ensureBrain(nil)
	prefs := b.GetPrefs()
	prefs.Style = "playful"
	b.SavePrefs(prefs)
	req := toolCallRequest(nil, nil, nil)
	if b.Agent().Name != "pirate" || req["model"] != "some/other" || req["temperature"] != 0.1 {
		t.Errorf("%s answers with %v", b.Agent().Name, req)
	}

	write("shell") // edited later into something Voice may not do
	if b.Agent().Name != "voice" {
		t.Errorf("%s answers, though it wants a shell", b.Agent().Name)
	}
	if err := Run([]string{"-agent", path}); err == nil {
		t.Error("an agent with a shell was accepted")
	}

	if err := Run([]string{"-agent", "default"}); err != nil {
		t.Fatal(err)
	}
	if mindModel() != brain.DefaultAgent().Model.Model {
		t.Errorf("model %s after going back", mindModel())
	}
	if loadVoicePrefs().Style != "playful" {
		t.Error("the style was lost")
	}
}
