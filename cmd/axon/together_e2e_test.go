package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/together"
)

func init() {
	if os.Getenv("AXON_TEST_FAST") != "" { // a daemon in a test: seconds stand for minutes
		together.Every, together.Gone, envPeersFor = 200*time.Millisecond, 1500*time.Millisecond, 500*time.Millisecond
	}
}

func (p *axonEnvProcess) off() {
	_ = p.cmd.Process.Kill()
	_, _ = p.cmd.Process.Wait()
	p.killDaemon()
}

// The user's computer is switched off. Axon on the phone goes on as if nothing
// had happened, from another machine, and hands back when the computer is on.
func TestAxonStaysItselfWhenTheComputerIsOff(t *testing.T) {
	e := newCLIEnv(t)
	e.llm.reply = func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		msgs, _ := body["messages"].([]any)
		last, _ := msgs[len(msgs)-1].(map[string]any)
		said, _ := json.Marshal(last["content"])
		from := "pc"
		if strings.Contains(string(raw), "you answer from lab") {
			from = "lab"
		}
		switch {
		case last["role"] == "tool":
			return []string{textChunk("I'll tell you."), usageChunk(5, 5)}
		case strings.Contains(string(said), "pasta"):
			return []string{toolChunk("t1", "pc_check", `{"action":"set_timer","seconds":8,"label":"pasta"}`), usageChunk(5, 5)}
		case strings.Contains(string(said), "who is my sister"):
			name := "I don't know"
			if strings.Contains(string(raw), "my sister is Ada") {
				name = "Ada"
			}
			return []string{textChunk(name + ", says " + from), usageChunk(5, 5)}
		}
		return []string{textChunk("Noted, says " + from), usageChunk(5, 5)}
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
		t.Setenv("XDG_CONFIG_HOME", m.xdg)
		t.Setenv("AppData", m.xdg)
		t.Setenv("AXON_DATA_DIR", filepath.Join(m.xdg, "data"))
		if _, err := os.Stat(m.userDir); err != nil {
			m.writeAxon(t, e.llm.srv.URL)
			m.writeAgent(t, "provider: fake\nmodel: m1\n")
			m.writeFile(t, filepath.Join(m.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
			if name == "pc" {
				m.writeFile(t, filepath.Join(m.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)
			}
		}
		return startAxonEnvAt(t, name, e.work, addr), m.userDir
	}
	_, labDir := machine("lab", labAt)
	pc, _ := machine("pc", pcAt)

	tg.say("my sister is Ada", 0)
	tg.reads(t, "Noted, says pc")
	tg.say("tell me when the pasta is ready", 0)
	tg.reads(t, "I'll tell you.")
	knows := func() bool { // a few seconds later the lab knows it too
		m, _ := os.ReadFile(filepath.Join(labDir, "voice", "memory.json"))
		w, _ := os.ReadFile(filepath.Join(labDir, "env-state", "timers.json"))
		p, _ := os.ReadFile(filepath.Join(labDir, "env-state", "phone.json"))
		return strings.Contains(string(m), "I'll tell you.") && strings.Contains(string(w), "pasta") && strings.Contains(string(p), `"chat":7`)
	}
	for end := time.Now().Add(20 * time.Second); !knows(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the lab never learned what was said")
		}
	}

	pc.off()
	tg.say("who is my sister", 0)
	tg.reads(t, "Ada, says lab")
	tg.reads(t, "Time's up: pasta.")

	pc, _ = machine("pc", pcAt)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(300 * time.Millisecond) {
		tg.say("hello", 0)
		if l := tg.reads(t, "Noted, says"); strings.HasSuffix(l.Text, "pc") {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the lab never handed back")
		}
	}
	tg.say("who is my sister", 0)
	tg.reads(t, "Ada, says pc")
	time.Sleep(time.Second)
	for len(tg.seen) > 0 {
		t.Errorf("the phone also showed %q", (<-tg.seen).Text)
	}

	// Who is not one of the user's machines learns nothing.
	r := httptest.NewRequest(http.MethodGet, "/v1/together", nil)
	r.RemoteAddr = "192.168.1.9:5000"
	own := &ownMachines{}
	if own.has(r.Context(), r.RemoteAddr) || !own.has(r.Context(), "127.0.0.1:99") {
		t.Error("who is the user's own is decided wrongly")
	}
}
