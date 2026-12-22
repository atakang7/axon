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

// Said once to Axon, known to every agent on every machine of the user, and
// what is not for work stays with Axon.
func TestAnAgentAnywhereKnowsWhatAxonWasTold(t *testing.T) {
	e := newCLIEnv(t)
	heard := make(chan string, 20)
	e.llm.reply = func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		heard <- string(raw)
		return []string{textChunk("Done."), usageChunk(5, 5)}
	}
	pcAt, labAt := freeAddr(t), freeAddr(t)
	t.Setenv("AXON_ENVS", pcAt+","+labAt)
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	t.Setenv("AXON_OWN", "127.0.0.1")
	t.Setenv("AXON_TEST_FAST", "1")
	for _, x := range []struct{ name, addr string }{{"lab", labAt}, {"pc", pcAt}} {
		m := *e
		m.xdg = filepath.Join(e.root, x.name)
		m.userDir = filepath.Join(m.xdg, "axon")
		t.Setenv("XDG_CONFIG_HOME", m.xdg)
		t.Setenv("AppData", m.xdg)
		t.Setenv("AXON_DATA_DIR", filepath.Join(m.xdg, "data"))
		m.writeAxon(t, e.llm.srv.URL)
		m.writeAgent(t, "provider: fake\nmodel: m1\n")
		m.writeFile(t, filepath.Join(m.userDir, ".env"), "FAKE_KEY=k\n")
		if x.name == "pc" {
			m.writeFile(t, filepath.Join(m.userDir, "voice", "profile.json"), `{"sections":{
				"preferences_and_rules":[{"key":"colour","value":"always sea blue","updated_at":"2026-12-01T10:00:00Z"}],
				"emotional_care":[{"key":"sleep","value":"sleeps badly","updated_at":"2026-12-01T10:00:00Z"}]}}`)
		}
		startAxonEnvAt(t, x.name, e.work, x.addr)
	}
	labFile := filepath.Join(e.root, "lab", "axon", "voice", "profile.json")
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if b, _ := os.ReadFile(labFile); strings.Contains(string(b), "sea blue") {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the lab never learned it")
		}
	}
	for _, at := range []string{pcAt, labAt} {
		r, err := http.Post("http://"+at+"/v1/agents/spawn", "application/json", strings.NewReader(`{"name":"a","initial_prompt":"make the shop"}`))
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		if r.StatusCode >= 300 {
			t.Fatalf("spawn: %s", r.Status)
		}
		select {
		case s := <-heard:
			if !strings.Contains(s, "always sea blue") || strings.Contains(s, "sleeps badly") {
				t.Errorf("%s: the agent was told %s", at, s)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("no agent ran")
		}
	}
}
