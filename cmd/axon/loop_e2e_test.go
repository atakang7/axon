package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/trust"
)

// userEnd is the user's side: it hears ACP events and sends prompts.
type userEnd struct {
	d    *axonEnvProcess
	cp   *control.HTTPClient
	seen daemonStream
}

func (p *axonEnvProcess) user(t *testing.T) userEnd {
	t.Helper()
	return userEnd{
		d:    p,
		cp:   &control.HTTPClient{BaseURL: p.url, HTTP: daemonRoad(t)},
		seen: p.listen(t, control.ACPPath),
	}
}

// asks starts an agent on a project that is a folder beside the others.
func (u userEnd) asks(t *testing.T, project, prompt string) {
	t.Helper()
	if _, err := u.cp.Spawn(context.Background(), control.SpawnSpec{Name: project, Project: project, InitialPrompt: prompt}); err != nil {
		t.Fatalf("spawn: %v", err)
	}
}

// answers sends follow-up words to the agent that emitted ev.
func (u userEnd) answers(t *testing.T, ev control.FleetEvent, text string) {
	t.Helper()
	if _, err := u.cp.Send(context.Background(), ev.AgentID, control.SendRequest{Prompt: text, Mode: control.ModeSteer}); err != nil {
		t.Fatalf("send: %v", err)
	}
}

// eventIn parses an ACP SSE notification line carrying a FleetEvent.
func eventIn(line string) (ev control.FleetEvent, ok bool) {
	data, ok := strings.CutPrefix(line, "data: ")
	if !ok {
		return ev, false
	}
	var note struct {
		Method string             `json:"method"`
		Params control.FleetEvent `json:"params"`
	}
	if json.Unmarshal([]byte(data), &note) != nil || note.Method != "_axon/event" {
		return ev, false
	}
	return note.Params, true
}

// hears waits for a FleetEvent whose summary contains words.
func (u userEnd) hears(t *testing.T, words string) control.FleetEvent {
	t.Helper()
	timeout := time.After(40 * time.Second)
	var got []string
	for {
		select {
		case l := <-u.seen:
			ev, ok := eventIn(l)
			if ok && ev.Kind == control.EventTurnDone && strings.Contains(ev.Summary, words) {
				return ev
			}
			got = append(got, l)
		case <-timeout:
			t.Fatalf("the user never heard %q, only %q", words, got)
		}
	}
}

// scriptedAgent answers as the coding agent's model. Its answers say whether it still knew what it was first asked.
func scriptedAgent(dir string) func(int, map[string]any) []string {
	return func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		all := string(raw)
		if body["tools"] == nil {
			return []string{hosttest.TextChunk("Shop page"), hosttest.UsageChunk(5, 5)}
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
			return []string{hosttest.TextChunk(answer), hosttest.UsageChunk(5, 5)}
		}
		args, _ := json.Marshal(map[string]string{"path": filepath.Join(dir, "shop.txt"), "content": what})
		return []string{hosttest.ToolChunk("w-"+what, "write_file", string(args)), hosttest.UsageChunk(5, 5)}
	}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// daemonRoad speaks with this machine's key, as you do at a terminal here.
func daemonRoad(t *testing.T) *http.Client {
	t.Helper()
	keys, err := trust.Open("", client.MachineName())
	if err != nil {
		t.Fatal(err)
	}
	return keys.Client(60 * time.Second)
}

func answers(t *testing.T, url string) bool {
	t.Helper()
	road := daemonRoad(t)
	road.Timeout = 500 * time.Millisecond
	resp, err := road.Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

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
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	addr := freeAddr(t)
	p := &axonEnvProcess{url: "https://" + addr, pids: t.TempDir()}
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
		waitGone(p.pids) // its agents are programs of their own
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
		if answers(t, p.url+"/status") {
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
	out, err := (&control.HTTPClient{BaseURL: p.url, HTTP: daemonRoad(t)}).List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The whole promise, with the real program: the user asks for something, hears
// about the result, and an answer to it reaches the one who made it, even when
// the daemon died in between.
func TestAskForItHearOfItCorrectIt(t *testing.T) {
	e := hosttest.New(t)
	shop := filepath.Join(e.Work, "shop")
	if err := os.MkdirAll(shop, 0o755); err != nil {
		t.Fatal(err)
	}
	e.LLM.Script(scriptedAgent(shop))
	e.WriteFile(t, filepath.Join(e.UserDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_OPENROUTER_URL", e.LLM.Srv.URL)
	made := func(want string) {
		t.Helper()
		if b, _ := os.ReadFile(filepath.Join(shop, "shop.txt")); string(b) != want {
			t.Fatalf("shop.txt is %q, want %q", b, want)
		}
	}
	axonEnv := startAxonEnv(t, e.Work)
	user := axonEnv.user(t)

	user.asks(t, "shop", "Build the shop page")
	first := user.hears(t, "The shop page is ready.")
	made("plain")

	user.answers(t, first, "make the title bigger")
	second := user.hears(t, "The shop title is bigger now.")
	made("bigger")

	axonEnv.killDaemon()
	time.Sleep(200 * time.Millisecond)
	axonEnv.wait(t)

	user = axonEnv.user(t)
	user.answers(t, second, "make it blue")
	user.hears(t, "The shop page is blue now.")
	made("blue")

	if as := axonEnv.agents(t); len(as) != 1 || as[0].Name != "shop" {
		t.Fatalf("one agent should have done it all, got %+v", as)
	}
}
