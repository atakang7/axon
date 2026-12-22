package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// "Fix the shop", said on the phone while the shop's computer is off: it waits,
// says so, and starts by itself when that computer is on again.
func TestWorkWaitsForAComputerThatIsOff(t *testing.T) {
	e := newCLIEnv(t)
	e.llm.reply = func(_ int, body map[string]any) []string {
		msgs, _ := body["messages"].([]any)
		last, _ := msgs[len(msgs)-1].(map[string]any)
		said, _ := json.Marshal(last["content"])
		switch {
		case last["role"] == "tool" && strings.Contains(string(said), "starts when lab is back"):
			return []string{textChunk("It starts when lab is back."), usageChunk(5, 5)}
		case last["role"] == "tool":
			return []string{textChunk("Unexpected: " + string(said)), usageChunk(5, 5)}
		case strings.Contains(string(said), "fix the shop please"):
			return []string{toolChunk("t1", "fleet_agents", `{"action":"spawn","project":"shop","prompt":"mend the cart"}`), usageChunk(5, 5)}
		}
		return []string{textChunk("The cart is mended."), usageChunk(5, 5)}
	}
	tg := newChat(t)
	pcAt, labAt := freeAddr(t), freeAddr(t)
	t.Setenv("AXON_ENVS", pcAt+","+labAt)
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	t.Setenv("AXON_OWN", "127.0.0.1")
	t.Setenv("AXON_TEST_FAST", "1")
	t.Setenv("AXON_TELEGRAM_URL", tg.URL)
	t.Setenv("AXON_OPENROUTER_URL", e.llm.srv.URL)
	machine := func(name, addr string) (*axonEnvProcess, string) {
		m := *e
		m.xdg = filepath.Join(e.root, name)
		m.userDir = filepath.Join(m.xdg, "axon")
		work := filepath.Join(e.root, name+"-work")
		t.Setenv("XDG_CONFIG_HOME", m.xdg)
		t.Setenv("AppData", m.xdg)
		t.Setenv("AXON_DATA_DIR", filepath.Join(m.xdg, "data"))
		if _, err := os.Stat(m.userDir); err != nil {
			m.writeAxon(t, e.llm.srv.URL)
			m.writeAgent(t, "provider: fake\nmodel: m1\n")
			m.writeFile(t, filepath.Join(m.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
			project := map[string]string{"pc": "blog", "lab": "shop"}[name]
			m.writeFile(t, filepath.Join(work, "projects", project, "README.md"), project)
			if name == "pc" {
				m.writeFile(t, filepath.Join(m.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)
			}
		}
		return startAxonEnvAt(t, name, work, addr), m.userDir
	}
	lab, _ := machine("lab", labAt)
	_, pcDir := machine("pc", pcAt)
	keptFile := filepath.Join(pcDir, "env-state", "later.json")
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(40 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	until("the pc never learned what is on the lab", func() bool {
		b, _ := os.ReadFile(keptFile)
		return strings.Contains(string(b), "shop")
	})

	lab.off()
	tg.say("fix the shop please", 0)
	tg.reads(t, "It starts when lab is back.")

	_, _ = machine("lab", labAt)
	until("the work never started on the lab", func() bool {
		resp, err := http.Get("http://" + labAt + "/v1/agents")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		var all []struct{ Cwd, Project string }
		return json.NewDecoder(resp.Body).Decode(&all) == nil && len(all) == 1 &&
			strings.HasSuffix(filepath.ToSlash(all[0].Cwd), "projects/shop")
	})
	until("it still waits", func() bool {
		b, _ := os.ReadFile(keptFile)
		return !strings.Contains(string(b), "mend the cart")
	})
}
