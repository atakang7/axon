package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUnwrapTrailingTailPipeEdges(t *testing.T) {
	for _, cmd := range []string{"| tail 5", "a || tail 5", "go test | tail 0", "go test | tail 99999999999999999999"} {
		if got, _, ok := unwrapTrailingTailPipe(cmd); ok || got != cmd {
			t.Errorf("%q unwrapped to %q", cmd, got)
		}
	}
}

func TestParseExecInputDefaults(t *testing.T) {
	dir := t.TempDir()
	ws := plainWS{dir}
	if _, _, err := parseAndValidateExecInput(json.RawMessage(`{`), ws, Limits{}); err == nil {
		t.Error("bad json")
	}
	if _, _, err := parseAndValidateExecInput(json.RawMessage(`{"command":" "}`), ws, Limits{}); err == nil {
		t.Error("empty command")
	}
	p, d, err := parseAndValidateExecInput(json.RawMessage(`{"command":"go test | tail -n 5","dir":"sub","tail_lines":50}`), ws, Limits{})
	def := DefaultLimits()
	if err != nil || d != filepath.Join(dir, "sub") || p.TailLines != 5 || p.TimeoutSeconds != int(def.ExecTimeout.Seconds()) {
		t.Errorf("%+v %s %v", p, d, err)
	}
	p, _, _ = parseAndValidateExecInput(json.RawMessage(`{"command":"x"}`), ws, Limits{})
	if p.TailLines != def.ExecTailLines {
		t.Errorf("tail default %d", p.TailLines)
	}
	p, _, _ = parseAndValidateExecInput(json.RawMessage(`{"command":"x","tail_lines":900,"timeout_seconds":900}`), ws, Limits{ExecMaxTailLines: 10, ExecMaxTimeout: time.Minute})
	if p.TailLines != 10 || p.TimeoutSeconds != 60 {
		t.Errorf("caps: %+v", p)
	}
}

func TestExecToolEdges(t *testing.T) {
	dir := t.TempDir()
	shells := NewBackgroundShellsAt(t.TempDir())
	t.Cleanup(shells.KillAll)
	lim := DefaultLimits()
	exec := ExecTool(plainWS{dir}, shells, lim)
	run := func(args string) (string, error) {
		return exec.Fn(context.Background(), json.RawMessage(args))
	}
	if _, err := run(`{`); err == nil {
		t.Error("bad json")
	}
	if _, err := run(`{"command":"echo x","dir":"missing"}`); err == nil {
		t.Error("a missing directory cannot start")
	}
	if _, err := run(`{"command":"echo x","dir":"missing","run_in_background":true}`); err == nil {
		t.Error("a missing directory cannot start in the background")
	}
	if out, _ := run(`{"command":"echo here","dir":"."}`); !strings.Contains(out, "dir: ") {
		t.Errorf("an explicit dir is shown: %s", out)
	}
	// binary output is not shown
	os.WriteFile(filepath.Join(dir, "b.bin"), []byte{0, 1, 2, 3}, 0o644)
	if out, _ := run(`{"command":"cat b.bin"}`); !strings.Contains(out, "[binary output") {
		t.Errorf("binary: %s", out)
	}
	// more error lines than are kept
	if out, _ := run(`{"command":"for i in $(seq 1 60); do echo error $i; done; seq 1 50","tail_lines":5}`); !strings.Contains(out, "[more error lines hidden]") {
		t.Errorf("rescued errors are capped: %s", out)
	}
	if out, _ := run(`{"command":"exit 141"}`); !strings.Contains(out, "SIGPIPE") {
		t.Errorf("sigpipe: %s", out)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(300 * time.Millisecond); cancel() }()
	if out, _ := exec.Fn(ctx, json.RawMessage(`{"command":"sleep 20"}`)); !strings.Contains(out, "cancelled") {
		t.Errorf("cancel: %s", out)
	}
	// a tiny output budget truncates
	small := ExecTool(plainWS{dir}, shells, Limits{ExecOutputBytes: 64})
	if out, _ := small.Fn(context.Background(), json.RawMessage(`{"command":"seq 1 200"}`)); !strings.Contains(out, "earlier lines hidden") {
		t.Errorf("budget: %s", out)
	}
}

func TestTailBufRescue(t *testing.T) {
	b := &tailBuf{limit: 16}
	b.Write([]byte(strings.Repeat("x", 40))) // no newline in what scrolls out
	b.Write([]byte("\nfatal: one\nok\n" + strings.Repeat("n\n", 20)))
	for i := 0; i < 40; i++ {
		b.Write([]byte("panic: again\n"))
	}
	b.Write([]byte("at the end there is no newline, error"))
	_, dropped, errs, more := b.snapshot()
	if dropped == 0 || len(errs) != maxRescuedLines || !more || !strings.Contains(errs[0], "fatal: one") {
		t.Errorf("dropped %d errs %d more %v: %v", dropped, len(errs), more, errs[:2])
	}
	if looksBinary("") || !looksBinary("\x01\x02\x03ab") || looksBinary("plain\ttext\n") {
		t.Error("looksBinary")
	}
}

func TestBashOutputAndKillEdges(t *testing.T) {
	shells := NewBackgroundShellsAt(t.TempDir())
	t.Cleanup(shells.KillAll)
	lim := DefaultLimits()
	out, kill := BashOutputTool(shells, lim), KillShellTool(shells, lim)
	ctx := context.Background()
	for _, tool := range []Tool{out, kill} {
		if _, err := tool.Fn(ctx, json.RawMessage(`{`)); err == nil {
			t.Error("bad json")
		}
		if _, err := tool.Fn(ctx, json.RawMessage(`{"shell_id":"bash_99"}`)); err == nil {
			t.Error("unknown shell")
		}
	}
	sh, err := shells.start("echo done", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := out.Fn(ctx, json.RawMessage(`{"shell_id":"`+sh.ID+`","wait_seconds":10}`)); err != nil || !strings.Contains(got, "done") {
		t.Errorf("%s %v", got, err)
	}
	os.Remove(sh.LogPath)
	if _, err := out.Fn(ctx, json.RawMessage(`{"shell_id":"`+sh.ID+`"}`)); err == nil {
		t.Error("a missing log cannot be read")
	}
}

func TestForegroundAbandonedAfterTimeout(t *testing.T) {
	p := &execInput{Command: "sleep 10", TimeoutSeconds: 1, TailLines: 10}
	out, err := runForeground(context.Background(), p, t.TempDir(), 1<<10, time.Nanosecond, nil, "")
	if err != nil || !strings.Contains(out, "escaped child") {
		t.Errorf("%s %v", out, err)
	}
	b := &tailBuf{limit: 4}
	b.Write([]byte("format it\nwhat at all\n" + strings.Repeat("z", 10)))
	if _, _, errs, _ := b.snapshot(); len(errs) != 0 {
		t.Errorf("keyword without an error shape is not rescued: %v", errs)
	}
}

func TestExecZeroLimitsFallback(t *testing.T) {
	sess := newFakeWorkspace(t.TempDir())

	p, _, err := parseAndValidateExecInput(json.RawMessage(`{"command":"echo hi"}`), sess, Limits{})
	if err != nil {
		t.Fatalf("parseAndValidateExecInput failed: %v", err)
	}
	if p.TailLines <= 0 {
		t.Fatalf("expected positive TailLines fallback, got %d", p.TailLines)
	}
	if p.TimeoutSeconds <= 0 {
		t.Fatalf("expected positive TimeoutSeconds fallback, got %d", p.TimeoutSeconds)
	}
}
