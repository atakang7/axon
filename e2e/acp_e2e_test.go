package e2e

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/acp"
	"github.com/atakang7/axon/agents/coder/host/hosttest"
)

// acpWindow is a real window: its own `axon -acp` process, spoken to only in
// the protocol.
type acpWindow struct {
	t *testing.T
	*acp.Agent
	cmd *exec.Cmd
	log strings.Builder

	mu   sync.Mutex
	news []acp.Update
	more chan struct{} // closed and replaced with each update
}

type procPipe struct {
	io.Reader
	io.WriteCloser
}

func openACP(t *testing.T) *acpWindow {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	w := &acpWindow{t: t, cmd: exec.Command(self, "-acp"), more: make(chan struct{})}
	w.cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir())
	in, _ := w.cmd.StdinPipe()
	out, _ := w.cmd.StdoutPipe()
	w.cmd.Stderr = &w.log
	if err := w.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = w.cmd.Process.Kill()
		_ = w.cmd.Wait()
		if t.Failed() {
			t.Logf("axon -acp said:\n%s", w.log.String())
		}
	})
	w.Agent, err = acp.Dial(t.Context(), procPipe{out, in}, acp.Window{
		Info: acp.Info{Name: "test"},
		Update: func(_ string, u acp.Update) {
			w.mu.Lock()
			w.news = append(w.news, u)
			close(w.more)
			w.more = make(chan struct{})
			w.mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// said joins what messages of one kind told this window.
func (w *acpWindow) said(kind string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var b strings.Builder
	for _, u := range w.news {
		if u.Kind == kind {
			b.WriteString(u.Text())
		}
	}
	return b.String()
}

// hears waits until messages of one kind contain want.
func (w *acpWindow) hears(kind, want string) {
	w.t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		w.mu.Lock()
		more := w.more
		w.mu.Unlock()
		if strings.Contains(w.said(kind), want) {
			return
		}
		select {
		case <-more:
		case <-deadline:
			w.t.Fatalf("never heard %q as %s; heard %q", want, kind, w.said(kind))
		}
	}
}

func (w *acpWindow) open(id, cwd string) string {
	w.t.Helper()
	s, err := w.Open(w.t.Context(), acp.Open{SessionID: id, Cwd: cwd})
	if err != nil {
		w.t.Fatalf("open %q: %v", id, err)
	}
	return s.SessionID
}

func (w *acpWindow) say(id, text string) acp.Done {
	w.t.Helper()
	ctx, stop := context.WithTimeout(w.t.Context(), 30*time.Second)
	defer stop()
	d, err := w.Prompt(ctx, acp.Prompt{SessionID: id, Prompt: []acp.Block{acp.Text(text)}})
	if err != nil {
		w.t.Fatalf("prompt: %v", err)
	}
	return d
}

// quit closes the window the way an editor does and waits for the process.
func (w *acpWindow) quit() {
	w.t.Helper()
	w.Hangup()
	done := make(chan struct{})
	go func() { _ = w.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		w.t.Fatal("axon -acp did not end when its window closed")
	}
}

// lastAsked is the newest user message of a model request.
func lastAsked(body map[string]any) (last, all string) {
	raw, _ := json.Marshal(body["messages"])
	var msgs []struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}
	_ = json.Unmarshal(raw, &msgs)
	for _, m := range msgs {
		if m.Role == "user" {
			c, _ := json.Marshal(m.Content)
			last = string(c)
		}
	}
	return last, string(raw)
}

// A job begun in one window goes on in another, with everything said before.
func TestASessionMovesFromOneWindowToTheNext(t *testing.T) {
	e := hosttest.New(t)
	var mu sync.Mutex
	var seen string
	e.LLM.Script(func(_ int, body map[string]any) []string {
		last, all := lastAsked(body)
		switch {
		case strings.Contains(last, "which colour"):
			mu.Lock()
			seen = all
			mu.Unlock()
			return []string{hosttest.TextChunk("teal, as you said"), hosttest.UsageChunk(10, 2)}
		case strings.Contains(last, "teal"):
			return []string{hosttest.TextChunk("noted"), hosttest.UsageChunk(10, 2)}
		}
		return []string{hosttest.TextChunk("ok"), hosttest.UsageChunk(10, 2)}
	})

	first := openACP(t)
	id := first.open("", e.Work)
	other := first.open("", e.Work)
	if id == other {
		t.Fatal("two new sessions are the same one")
	}
	if d := first.say(id, "the door is teal"); d.StopReason != acp.StopEndTurn {
		t.Fatalf("stopped because %q", d.StopReason)
	}
	first.say(other, "something else entirely")
	first.quit()

	second := openACP(t)
	if !second.Loads || !second.Lists {
		t.Fatal("the agent does not say it can list and load sessions")
	}
	list, err := second.Sessions(t.Context(), e.Work)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]acp.Session{}
	for _, s := range list {
		found[s.ID] = s
	}
	if len(found) != 2 || found[id].Title == "" || found[id].Cwd != e.Work || found[id].UpdatedAt == "" {
		t.Fatalf("listed %+v, want %s and %s with title, folder and time", list, id, other)
	}
	second.open(id, e.Work)
	// The past arrives before the answer to load does.
	if u, a := second.said(acp.UpdateUser), second.said(acp.UpdateAgent); !strings.Contains(u, "the door is teal") || !strings.Contains(a, "noted") || strings.Contains(u, "entirely") {
		t.Fatalf("replayed user %q, agent %q", u, a)
	}
	second.say(id, "which colour is the door?")
	second.hears(acp.UpdateAgent, "teal, as you said")
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(seen, "the door is teal") || !strings.Contains(seen, "noted") {
		t.Fatalf("the model did not get the first window's conversation: %s", seen)
	}
}

// Two windows hold one session at the same time: both see the work, either may
// speak, and either may stop it, whoever runs it.
func TestTwoWindowsShareOneLiveSession(t *testing.T) {
	e := hosttest.New(t)
	started := make(chan struct{}, 4)
	release := make(chan struct{}, 1)
	e.LLM.Script(func(_ int, body map[string]any) []string {
		last, _ := lastAsked(body)
		switch {
		case strings.Contains(last, "slow"):
			started <- struct{}{}
			select {
			case <-release:
			case <-time.After(20 * time.Second):
			}
			return []string{hosttest.TextChunk("slow is done"), hosttest.UsageChunk(10, 2)}
		case strings.Contains(last, "from the second"):
			return []string{hosttest.TextChunk("hello second"), hosttest.UsageChunk(10, 2)}
		}
		return []string{hosttest.TextChunk("ok"), hosttest.UsageChunk(10, 2)}
	})
	first, second := openACP(t), openACP(t)
	id := first.open("", e.Work)
	first.say(id, "begin")

	answered := make(chan acp.Done, 1)
	go func() {
		d, _ := first.Prompt(t.Context(), acp.Prompt{SessionID: id, Prompt: []acp.Block{acp.Text("a slow job")}})
		answered <- d
	}()
	<-started

	// It is running in the first window's process; the second simply opens it.
	second.open(id, e.Work)
	second.hears(acp.UpdateUser, "a slow job")
	release <- struct{}{}
	second.hears(acp.UpdateAgent, "slow is done")
	if d := <-answered; d.StopReason != acp.StopEndTurn {
		t.Fatalf("the first window's job ended with %q", d.StopReason)
	}

	second.say(id, "from the second")
	first.hears(acp.UpdateUser, "from the second")
	first.hears(acp.UpdateAgent, "hello second")

	// The other window may stop it.
	go func() {
		d, _ := first.Prompt(t.Context(), acp.Prompt{SessionID: id, Prompt: []acp.Block{acp.Text("another slow job")}})
		answered <- d
	}()
	<-started
	if err := second.Cancel(id); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-answered:
		if d.StopReason != acp.StopCancelled {
			t.Fatalf("stopped because %q", d.StopReason)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the second window could not stop the work")
	}
	release <- struct{}{} // the model's server need not wait for anyone

	// The window that ran it goes away; the session does not.
	first.quit()
	second.open(id, e.Work)
	second.say(id, "from the second, again")
	second.hears(acp.UpdateAgent, "hello second")
}

// The window closes while its job is running: the job is finished, not lost.
func TestAJobOutlivesItsWindow(t *testing.T) {
	e := hosttest.New(t)
	started, release := make(chan struct{}), make(chan struct{})
	begun := sync.OnceFunc(func() { close(started) }) // a slow answer is asked for twice
	e.LLM.Script(func(_ int, body map[string]any) []string {
		if last, _ := lastAsked(body); body["tools"] != nil && strings.Contains(last, "slow") {
			begun()
			<-release
			return []string{hosttest.TextChunk("finished without you"), hosttest.UsageChunk(10, 2)}
		}
		return []string{hosttest.TextChunk("ok"), hosttest.UsageChunk(10, 2)}
	})
	first := openACP(t)
	id := first.open("", e.Work)
	go func() {
		_, _ = first.Prompt(t.Context(), acp.Prompt{SessionID: id, Prompt: []acp.Block{acp.Text("a slow job")}})
	}()
	<-started
	go first.Hangup() // returns only when the job is done

	second := openACP(t)
	second.open(id, e.Work)
	close(release)
	second.hears(acp.UpdateAgent, "finished without you")
}
