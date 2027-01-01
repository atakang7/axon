package terminal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/terminal/ui"
)

func TestInteractiveAgentStartFailure(t *testing.T) {
	e := hosttest.New(t)
	e.WriteAgent(t, "provider: fake\nmodel: m1\nmcp_servers:\n  x: {command: '"+filepath.Join(e.Root, "nope")+"'}\n")
	old := runUI
	runUI = func(context.Context, *ui.Bridge, ui.Options) error { t.Error("UI started"); return nil }
	defer func() { runUI = old }()
	if _, err := runWindow(t); err == nil {
		t.Error("agent start failure must surface")
	}
}

func TestRunInteractiveWiresTheUI(t *testing.T) {
	e := hosttest.New(t)
	old := runUI
	t.Cleanup(func() { runUI = old })
	var got ui.Options
	runUI = func(ctx context.Context, b *ui.Bridge, o ui.Options) error {
		got = o
		if o.Step == nil || o.Interrupt == nil {
			t.Error("expected ACP Step and Interrupt hooks")
		} else if err := o.Step(ctx, "hello"); err != nil {
			t.Errorf("ACP step: %v", err)
		}
		o.OnModelChanged("fake", "m2")
		o.OnPrunerChanged("fake", "m1")
		o.OnExplorerChanged("fake", "m1")
		return nil
	}
	if stderr, err := runWindow(t); err != nil {
		t.Fatalf("interactive: %v\n%s", err, stderr)
	}
	if got.Agent == nil || got.ModelName != "m1" {
		t.Errorf("options = %+v", got)
	}
	data, _ := os.ReadFile(filepath.Join(e.UserDir, "axon.yaml"))
	if !strings.Contains(string(data), "model: m2") || !strings.Contains(string(data), "explorer") {
		t.Errorf("choices not saved:\n%s", data)
	}

	runUI = func(context.Context, *ui.Bridge, ui.Options) error { return errors.New("tty") }
	if _, err := runWindow(t); err == nil {
		t.Error("UI error must surface")
	}
}

func TestAnInterruptedRunIsNotAnError(t *testing.T) {
	hosttest.New(t)
	old := host.OnceContext
	t.Cleanup(func() { host.OnceContext = old })
	host.OnceContext = func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		return ctx, func() {}
	}
	l, err := host.Prepare(host.Options{})
	if err != nil {
		t.Fatal(err)
	}
	hosttest.Output(t, func() { err = Once(l, "hi") })
	if err != nil {
		t.Errorf("an interrupted run is not an error: %v", err)
	}
}

// runWindow opens the terminal window in this folder.
func runWindow(t *testing.T) (stderr string, err error) {
	t.Helper()
	_, stderr = hosttest.Output(t, func() {
		var l host.Launch
		if l, err = host.Prepare(host.Options{}); err == nil {
			err = Run(l, Updates{})
		}
	})
	return stderr, err
}

func TestAReplacedWindowComesBackInItsSession(t *testing.T) {
	hosttest.New(t)
	old := runUI
	t.Cleanup(func() { runUI = old })
	var paths []string
	runUI = func(ctx context.Context, _ *ui.Bridge, o ui.Options) error {
		if err := o.Step(ctx, "hello"); err != nil {
			t.Errorf("step: %v", err)
		}
		paths = append(paths, o.Agent.SessionPath())
		return nil
	}
	for _, id := range []func() string{
		func() string { return "" },
		func() string { return strings.TrimSuffix(filepath.Base(paths[0]), filepath.Ext(paths[0])) },
	} {
		t.Setenv(resumeEnv, id())
		if stderr, err := runWindow(t); err != nil {
			t.Fatalf("%v\n%s", err, stderr)
		}
	}
	if paths[0] != paths[1] {
		t.Errorf("came back in another session: %q", paths)
	}
}
