package voice

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/v2/agents/voice/brain"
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
	t.Cleanup(func() { picked = "" })
	t.Setenv("OPENROUTER_API_KEY", "k")

	write("web_lookup")
	picked = path
	req := toolCallRequest(nil, nil, nil)
	if name := pickedAgent().Name; name != "pirate" || req["model"] != "some/other" || req["temperature"] != 0.1 {
		t.Errorf("%s answers with %v", name, req)
	}

	write("shell") // edited later into something Voice may not do
	if name := pickedAgent().Name; name != "voice" {
		t.Errorf("%s answers, though it wants a shell", name)
	}
	if _, err := (&server{}).open(); err == nil {
		t.Error("an agent with a shell was accepted")
	}
	picked = ""
	if mindModel() != brain.DefaultAgent().Model.Model {
		t.Errorf("model %s after going back", mindModel())
	}
}
