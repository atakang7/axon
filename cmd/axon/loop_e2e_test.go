package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// phoneChat stands in for Telegram, with the user's phone on the other side.
type phoneChat struct {
	*httptest.Server
	seen chan chatLine

	mu    sync.Mutex
	next  int64
	typed []typedUpdate // not confirmed by axon yet: given again, as Telegram does
}

type typedUpdate struct {
	id   int64
	json string
}

func (c *phoneChat) waiting(offset int64) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.typed) > 0 && c.typed[0].id < offset {
		c.typed = c.typed[1:]
	}
	var all []string
	for _, u := range c.typed {
		all = append(all, u.json)
	}
	return strings.Join(all, ",")
}

type chatLine struct {
	ID   int64
	Text string `json:"text"`
}

func newChat(t *testing.T) *phoneChat {
	c := &phoneChat{seen: make(chan chatLine, 99), next: 100}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch filepath.Base(r.URL.Path) {
		case "getUpdates":
			var in struct {
				Offset int64 `json:"offset"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			ups := ""
			for range 10 {
				if ups = c.waiting(in.Offset); ups != "" || r.Context().Err() != nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			fmt.Fprintf(w, `{"ok":true,"result":[%s]}`, ups)
		case "sendMessage":
			line := chatLine{ID: c.id()}
			_ = json.NewDecoder(r.Body).Decode(&line)
			c.seen <- line
			fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, line.ID)
		default:
			io.WriteString(w, `{"ok":true,"result":true}`)
		}
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *phoneChat) id() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	return c.next
}

// say types a message on the phone, as an answer to another one if to is set.
func (c *phoneChat) say(text string, to int64) {
	id := c.id()
	m := map[string]any{"message_id": id, "chat": map[string]any{"id": 7, "type": "private"}, "text": text}
	if to != 0 {
		m["reply_to_message"] = map[string]any{"message_id": to}
	}
	b, _ := json.Marshal(map[string]any{"update_id": id, "message": m})
	c.mu.Lock()
	defer c.mu.Unlock()
	c.typed = append(c.typed, typedUpdate{id, string(b)})
}

// reads waits for a message on the phone that has the given words.
func (c *phoneChat) reads(t *testing.T, words string) chatLine {
	t.Helper()
	timeout := time.After(40 * time.Second)
	var got []string
	for {
		select {
		case l := <-c.seen:
			if strings.Contains(l.Text, words) {
				return l
			}
			got = append(got, l.Text)
		case <-timeout:
			t.Fatalf("the phone never showed %q, only %q", words, got)
		}
	}
}

// scriptedPeople answers as the voice brain and as the coding agent. The
// agent's answers say whether it still knew what it was first asked.
func scriptedPeople(dir string) func(int, map[string]any) []string {
	return func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		all := string(raw)
		msgs, _ := body["messages"].([]any)
		last, _ := msgs[len(msgs)-1].(map[string]any)
		if body["model"] == voiceRouteModel {
			if last["role"] == "tool" {
				return []string{textChunk("I'm building it."), usageChunk(5, 5)}
			}
			args := `{"action":"spawn","name":"shop","project":"shop","prompt":"Build the shop page"}`
			return []string{toolChunk("b1", "fleet_agents", args), usageChunk(5, 5)}
		}
		if body["tools"] == nil {
			return []string{textChunk("Shop page"), usageChunk(5, 5)}
		}
		what, answer := "plain", "The shop page is ready."
		switch {
		case strings.Contains(all, "make it blue"):
			what, answer = "blue", "The shop page is blue now."
		case strings.Contains(all, "make the title bigger"):
			what, answer = "bigger", "The shop title is bigger now."
		}
		if strings.Contains(all, `"tool_call_id":"w-`+what) {
			if !strings.Contains(all, "Build the shop page") {
				answer = "I forgot what this is about."
			}
			return []string{textChunk(answer), usageChunk(5, 5)}
		}
		args, _ := json.Marshal(map[string]string{"path": filepath.Join(dir, "shop.txt"), "content": what})
		return []string{toolChunk("w-"+what, "write_file", string(args)), usageChunk(5, 5)}
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	for {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		l.Close()
		// The system may give a port again once it is let go: two machines of
		// one test would then be one.
		if _, given := givenAddrs.LoadOrStore(addr, true); !given {
			return addr
		}
	}
}

var givenAddrs sync.Map

// axonEnvProcess is `axon env` as a user runs it: the supervisor, and the
// daemon under it.
type axonEnvProcess struct {
	url, pids string
	cmd       *exec.Cmd
	log       string
}

func startAxonEnv(t *testing.T, folder string) *axonEnvProcess {
	t.Helper()
	return startAxonEnvAs(t, "here", folder)
}

func startAxonEnvAs(t *testing.T, name, folder string) *axonEnvProcess {
	t.Helper()
	return startAxonEnvAt(t, name, folder, freeAddr(t))
}

func startAxonEnvAt(t *testing.T, name, folder, addr string) *axonEnvProcess {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := &axonEnvProcess{url: "http://" + addr, pids: t.TempDir()}
	p.log = filepath.Join(p.pids, "log")
	out, err := os.Create(p.log)
	if err != nil {
		t.Fatal(err)
	}
	p.cmd = exec.Command(self, "env", "-name", name, "-folder", folder, "-listen", addr)
	p.cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+p.pids)
	p.cmd.Stdout, p.cmd.Stderr = out, out
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.cmd.Process.Kill() // first, or it would start another daemon
		_ = p.cmd.Wait()
		p.killDaemon()
		out.Close()
		if t.Failed() {
			b, _ := os.ReadFile(p.log)
			t.Logf("axon env said:\n%s", b)
		}
	})
	p.wait(t)
	return p
}

func (p *axonEnvProcess) wait(t *testing.T) {
	t.Helper()
	// Tries inside the limit, too: a PC that slept meanwhile used up only the clock.
	for end, tries := time.Now().Add(20*time.Second), 0; tries < 40 || time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		tries++
		if envAnswers(p.url + "/status") {
			return
		}
	}
	t.Fatal("axon env does not answer")
}

// killDaemon ends the daemon the hard way, as a crash would.
func (p *axonEnvProcess) killDaemon() {
	files, _ := os.ReadDir(p.pids)
	for _, f := range files {
		pid, err := strconv.Atoi(f.Name())
		child, _ := os.ReadFile(filepath.Join(p.pids, f.Name()))
		if err != nil || string(child) != "1" {
			continue
		}
		if pr, err := os.FindProcess(pid); err == nil {
			_ = pr.Kill()
			_, _ = pr.Wait()
		}
		_ = os.Remove(filepath.Join(p.pids, f.Name()))
	}
}

func (p *axonEnvProcess) agents(t *testing.T) []control.AgentState {
	t.Helper()
	res, err := http.Get(p.url + "/v1/agents")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out []control.AgentState
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// The whole promise, with the real program: the user says what they want on
// the phone, the result comes to the phone, and an answer to it reaches the
// one who made it, even when the daemon died in between.
func TestSayItGetItCorrectItFromThePhone(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	e := newCLIEnv(t)
	t.Setenv("PATH", e.bin+string(os.PathListSeparator)+filepath.Dir(git))
	shop := filepath.Join(e.work, "shop")
	if err := os.MkdirAll(shop, 0o755); err != nil {
		t.Fatal(err)
	}
	e.llm.reply = scriptedPeople(shop)
	tg := newChat(t)
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	e.writeFile(t, filepath.Join(e.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_TELEGRAM_URL", tg.URL)
	t.Setenv("AXON_OPENROUTER_URL", e.llm.srv.URL)
	made := func(want string) {
		t.Helper()
		if b, _ := os.ReadFile(filepath.Join(shop, "shop.txt")); string(b) != want {
			t.Fatalf("shop.txt is %q, want %q", b, want)
		}
	}
	axonEnv := startAxonEnv(t, e.work)

	tg.say("I want a shop page", 0)
	first := tg.reads(t, "The shop page is ready.")
	made("plain")

	tg.say("make the title bigger", first.ID)
	second := tg.reads(t, "The shop title is bigger now.")
	made("bigger")
	known := filepath.Join(e.userDir, "stream")
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if b, _ := os.ReadFile(known); strings.Contains(string(b), fmt.Sprintf(`/sent/%d"`, second.ID)) {
			break // what the message is about is kept
		}
		if time.Now().After(end) {
			t.Fatal("the message was never linked to its result")
		}
	}

	axonEnv.killDaemon()
	time.Sleep(200 * time.Millisecond)
	axonEnv.wait(t)

	tg.say("make it blue", second.ID)
	blue := tg.reads(t, "The shop page is blue now.")
	if !strings.Contains(blue.Text, "I couldn't check it.") {
		t.Errorf("nobody checked it, and the phone shows %q", blue.Text)
	}
	made("blue")

	// What was made before the crash can still be taken back, step by step.
	tg.say("undo", second.ID)
	tg.reads(t, "Nothing is changed yet")
	made("blue")
	tg.say("undo that", blue.ID)
	tg.reads(t, "Undone.")
	made("bigger")
	tg.say("bring it back", blue.ID)
	tg.reads(t, "It's back, just as it was.")
	made("blue")
	tg.say("undo that", blue.ID)
	tg.reads(t, "Undone.")
	made("bigger")
	tg.say("Undo.", second.ID)
	tg.reads(t, "Undone.")
	made("plain")

	if as := axonEnv.agents(t); len(as) != 1 || as[0].Name != "shop" {
		t.Fatalf("one agent should have done it all, got %+v", as)
	}
}
