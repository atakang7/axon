package runner

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// As a subprocess this test binary stands in for an agent CLI at work. "child"
// is a program the agent started: it holds the agent's output open and, for as
// long as it lives, keeps touching a file.
func init() {
	beat := os.Getenv("AXON_CLI_BEAT")
	switch os.Getenv("AXON_CLI_DOES") {
	case "child":
		for range 600 {
			if _, err := os.Stat(beat + ".stop"); err == nil {
				break
			}
			_ = os.WriteFile(beat, []byte(strconv.FormatInt(time.Now().UnixNano(), 10)), 0o600)
			time.Sleep(50 * time.Millisecond)
		}
		os.Exit(0)
	case "long line":
		fmt.Printf(`{"type":"user","message":{"content":[{"type":"tool_result","text":"%s"}]}}`+"\n", strings.Repeat("x", 5<<20))
		fmt.Println(`{"type":"result","result":"done"}`)
		fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"done"}}`)
		os.Exit(0)
	case "leaves a program", "works on":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "AXON_CLI_DOES=child")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			os.Exit(3)
		}
		if os.Getenv("AXON_CLI_DOES") == "works on" {
			time.Sleep(30 * time.Second)
		}
		fmt.Println(`{"type":"result","result":"done"}`)
		fmt.Println(`{"type":"item.completed","item":{"type":"agent_message","text":"done"}}`)
		os.Exit(0)
	}
}

func cliHandles(t *testing.T) map[string]control.WorkerHandle {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]control.WorkerHandle{}
	claude := NewClaudeDriver(t.TempDir())
	claude.Bin = exe
	codex := NewCodexDriver(t.TempDir())
	codex.Bin = exe
	for name, d := range map[string]Driver{"claude": claude, "codex": codex} {
		h, err := d.Open(context.Background(), control.SpawnSpec{}, "")
		if err != nil {
			t.Fatal(err)
		}
		out[name] = h
	}
	return out
}

type stepped struct {
	reply string
	err   error
}

func startStep(ctx context.Context, h control.WorkerHandle) chan stepped {
	c := make(chan stepped, 1)
	go func() { r, err := h.Step(ctx, "go", nil); c <- stepped{r, err} }()
	return c
}

func within(t *testing.T, d time.Duration, c chan stepped) stepped {
	t.Helper()
	select {
	case s := <-c:
		return s
	case <-time.After(d):
		t.Fatal("the turn never ended")
		return stepped{}
	}
}

// alive reports whether the program that touches beat still runs.
func alive(beat string) bool {
	a, _ := os.ReadFile(beat)
	time.Sleep(400 * time.Millisecond)
	b, _ := os.ReadFile(beat)
	return string(a) != string(b)
}

// stillBeats waits for a sign of life after now: on a busy machine a program
// that lives may take seconds to give its first.
func stillBeats(beat string, d time.Duration) bool {
	was, _ := os.ReadFile(beat)
	for until := time.Now().Add(d); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		if now, _ := os.ReadFile(beat); len(now) > 0 && string(now) != string(was) {
			return true
		}
	}
	return false
}

// A tool result can carry a whole picture on one line.
func TestAVeryLongLineDoesNotHangTheTurn(t *testing.T) {
	t.Setenv("AXON_CLI_DOES", "long line")
	for name, h := range cliHandles(t) {
		t.Run(name, func(t *testing.T) {
			if s := within(t, 10*time.Second, startStep(context.Background(), h)); s.err != nil || s.reply != "done" {
				t.Fatalf("%.80q %v", s.reply, s.err)
			}
		})
	}
}

// An agent may leave a server running for the user; its turn is over anyway.
func TestAProgramLeftRunningDoesNotHoldTheTurn(t *testing.T) {
	t.Setenv("AXON_CLI_DOES", "leaves a program")
	for name, h := range cliHandles(t) {
		t.Run(name, func(t *testing.T) {
			beat := filepath.Join(t.TempDir(), "beat")
			t.Setenv("AXON_CLI_BEAT", beat)
			t.Cleanup(func() { endBeat(beat) })
			if s := within(t, 10*time.Second, startStep(context.Background(), h)); s.err != nil || s.reply != "done" {
				t.Fatalf("%q %v", s.reply, s.err)
			}
			if !stillBeats(beat, 5*time.Second) {
				t.Error("the program the agent left for the user was ended")
			}
		})
	}
}

// Stopping an agent, or the daemon behind it, ends the programs it started too.
func TestStoppingAnAgentEndsWhatItStarted(t *testing.T) {
	t.Setenv("AXON_CLI_DOES", "works on")
	for _, how := range []string{"interrupt", "cancel"} {
		for name, h := range cliHandles(t) {
			t.Run(how+" "+name, func(t *testing.T) {
				beat := filepath.Join(t.TempDir(), "beat")
				t.Setenv("AXON_CLI_BEAT", beat)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				c := startStep(ctx, h)
				for i := 0; ; i++ {
					if _, err := os.Stat(beat); err == nil {
						break
					}
					if i > 500 {
						t.Fatal("the agent did not start")
					}
					time.Sleep(20 * time.Millisecond)
				}
				if how == "cancel" {
					cancel()
				} else if !h.Interrupt() {
					t.Fatal("nothing to interrupt")
				}
				if s := within(t, 10*time.Second, c); s.err == nil {
					t.Fatalf("a stopped turn passed for finished: %q", s.reply)
				}
				if alive(beat) {
					t.Error("a program it started still runs")
				}
				if h.Interrupt() {
					t.Error("an agent at rest was interrupted")
				}
			})
		}
	}
}

// endBeat asks the left-over program to end and waits until it has.
func endBeat(beat string) {
	_ = os.WriteFile(beat+".stop", nil, 0o600)
	for i := 0; i < 10 && alive(beat); i++ {
	}
}
