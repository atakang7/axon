package env

import (
	"context"
	"net"
	"runtime"
	"strings"
	"testing"
	"time"
)

// machine is a machine with a daemon and a client that knows only its name.
func machine(t *testing.T) (*Client, context.CancelFunc, chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d := &Daemon{Name: "pc", Dir: t.TempDir(), Net: netOf("")}
	ended := make(chan error, 1)
	go func() { ended <- d.serve(ctx, ln) }()
	t.Cleanup(cancel)
	return &Client{Net: netOf(""), Port: ln.Addr().(*net.TCPAddr).Port}, cancel, ended
}

func script(unix, windows string) string {
	if runtime.GOOS == "windows" {
		return windows
	}
	return unix
}

// said reads until want was said or the program ended.
func said(t *testing.T, c *Client, name, want string) (string, Output) {
	t.Helper()
	all, from := "", int64(0)
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		o, err := c.Output(context.Background(), "pc", name, from, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		all, from = all+o.Text, o.Next
		if want != "" && strings.Contains(all, want) || !o.Ended.IsZero() {
			return all, o
		}
	}
	t.Fatalf("%s never said %q: %q", name, want, all)
	return "", Output{}
}

func TestAProgramOutlivesItsCaller(t *testing.T) {
	c, _, _ := machine(t)
	ctx, leave := context.WithCancel(context.Background())
	echo := script(`echo ready; while read x; do echo "got $x"; [ "$x" = bye ] && exit 7; done`,
		`'ready'; while ($true) { $x = [Console]::In.ReadLine(); "got $x"; if ($x -eq 'bye') { exit 7 } }`)
	if err := c.Run(ctx, "pc", "echo", Program{Command: echo}); err != nil {
		t.Fatal(err)
	}
	leave()

	back := &Client{Net: c.Net, Port: c.Port}
	said(t, back, "echo", "ready")
	bg := context.Background()
	if err := back.Run(bg, "pc", "echo", Program{Command: "echo x"}); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second one with that name: %v", err)
	}
	if err := back.Send(bg, "pc", "echo", "günaydın\n"); err != nil {
		t.Fatal(err)
	}
	said(t, back, "echo", script("got günaydın", "got g"))
	if err := back.Send(bg, "pc", "echo", "bye\n"); err != nil {
		t.Fatal(err)
	}
	if _, o := said(t, back, "echo", ""); o.Exit != 7 {
		t.Fatalf("exit %d", o.Exit)
	}
	if err := back.Send(bg, "pc", "echo", "x"); err == nil {
		t.Fatal("sent to a program that ended")
	}
	if list, err := back.Programs(bg, "pc"); err != nil || len(list) != 1 || list[0].Ended.IsZero() {
		t.Fatalf("list %+v %v", list, err)
	}
	if err := back.Stop(bg, "pc", "none"); err == nil || !strings.Contains(err.Error(), "no program") {
		t.Fatalf("stop: %v", err)
	}
	if err := back.Run(bg, "pc", "../x", Program{Command: "x"}); err == nil {
		t.Fatal("bad name taken")
	}
	if err := back.Run(bg, "lab", "x", Program{Command: "x"}); err == nil {
		t.Fatal("a machine that is not there")
	}
}

func TestStopAndTheDaemonsEndReachTheWholeProgram(t *testing.T) {
	c, end, ended := machine(t)
	bg := context.Background()
	// The shell starts another program and waits for it.
	long := script("sleep 300 & echo on; wait", "'on'; powershell -NoProfile -Command 'Start-Sleep 300'")
	for _, name := range []string{"one", "two"} {
		if err := c.Run(bg, "pc", name, Program{Command: long}); err != nil {
			t.Fatal(err)
		}
		said(t, c, name, "on")
	}
	if err := c.Stop(bg, "pc", "one"); err != nil {
		t.Fatal(err)
	}
	if _, o := said(t, c, "one", ""); o.Ended.IsZero() {
		t.Fatal("still running")
	}
	end()
	select {
	case <-ended:
	case <-time.After(15 * time.Second):
		t.Fatal("the daemon waits for its programs for ever")
	}
}

func TestOutputIsBoundedAndKeepsLettersWhole(t *testing.T) {
	p := &program{more: make(chan struct{})}
	_, _ = p.Write([]byte("a\xc3"))
	o := p.read(context.Background(), 0, 0)
	if o.Text != "a" || o.Next != 1 {
		t.Fatalf("%+v", o)
	}
	_, _ = p.Write([]byte("\xbc"))
	if o = p.read(context.Background(), o.Next, 0); o.Text != "ü" {
		t.Fatalf("%+v", o)
	}
	_, _ = p.Write(make([]byte, keepOutput))
	if o = p.read(context.Background(), 0, 0); !o.Cut || len(o.Text) != keepOutput || o.Next != keepOutput+3 {
		t.Fatalf("cut %v, %d, next %d", o.Cut, len(o.Text), o.Next)
	}
}
