package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime/pprof"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/agents/voice"
	codercli "github.com/atakang7/axon/v2/coder/cli"
	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/coder/serve"
	daemoncli "github.com/atakang7/axon/v2/daemon/cli"
	devicetools "github.com/atakang7/axon/v2/daemon/tools"
	"github.com/atakang7/axon/v2/mobile"
	"github.com/atakang7/axon/v2/plug/clickhouse"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/terminal"
	"github.com/atakang7/axon/v2/tools/chrome"
	"github.com/atakang7/axon/v2/tools/pchelper"
	axonvoice "github.com/atakang7/axon/v2/voice"
)

// profileFor writes to out where the CPU goes, one file per stretch of time.
func profileFor(out string, each time.Duration) {
	for i := 1; ; i++ {
		f, err := os.Create(fmt.Sprintf("%s-%d.cpu", out, i))
		if err != nil {
			return
		}
		_ = pprof.StartCPUProfile(f)
		time.Sleep(each)
		pprof.StopCPUProfile()
		_ = f.Close()
	}
}

// The test binary plays every program of Axon.
func init() {
	inside = map[string]func([]string) error{
		piece.Chrome: chrome.Run, piece.Coder: codercli.Run, piece.Daemon: daemoncli.Main,
		piece.Mobile: mobile.Main, piece.PCHelper: pchelper.Run, piece.Terminal: terminal.Main,
		piece.Voice: axonvoice.Main, piece.VoiceAgent: voice.Run,
	}
	piece.Plays = append([]string{piece.Launcher}, piece.All...)
	// An agent for one prompt is no program of its own here, so a test can look
	// at it and hold its model.
	terminal.StartAgent = func(args []string) (io.ReadWriteCloser, func() error, error) {
		l, err := codercli.Launch(args)
		if err != nil {
			return nil, nil, err
		}
		here, there := net.Pipe()
		agent := serve.New(context.Background(), l)
		go func() { _ = agent.Serve(there) }()
		return here, func() error { agent.Close(); return nil }, nil
	}
}

// TestMain lets the test binary be axon itself: with AXON_TEST_PIDS set it is,
// and leaves its process number in that folder.
func TestMain(m *testing.M) {
	// Agents made by a test are nobody's to see.
	host.Announce = func(string) func(axon.Activity) { return nil }
	if dir := os.Getenv("AXON_TEST_PIDS"); dir != "" {
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprint(os.Getpid())), []byte(os.Getenv(piece.KeptEnv)), 0o600)
		// Written here as well: a busy PC takes a while to get to the child.
		host.Outlives = func(pid int) { _ = os.WriteFile(filepath.Join(dir, fmt.Sprint(pid)), nil, 0o600) }
		if os.Getenv("AXON_TEST_NO_CALL_LIMIT") != "" {
			voice.DisableCallLimits()
		}
		if out := os.Getenv("AXON_TEST_PROFILE"); out != "" && os.Getenv(piece.KeptEnv) == "1" {
			go profileFor(out, 25*time.Second)
		}
		if os.Getenv(piece.KeptEnv) == "1" {
			go crashWhenAsked(filepath.Join(dir, "crash"))
		}
		clickhouse.Delay = 100 * time.Millisecond
		if d, err := time.ParseDuration(os.Getenv("AXON_TEST_COPY_DELAY")); err == nil {
			clickhouse.Delay = d
		}
		if d, err := time.ParseDuration(os.Getenv("AXON_TEST_EXEC_WAIT")); err == nil {
			devicetools.ExecWait = d
		}
		main()
		os.Exit(0)
	}
	if mode := os.Getenv("AXON_TEST_FAKE_CANDIDATE"); mode != "" {
		os.Exit(fakeCandidate(mode, os.Args[1:]))
	}
	os.Exit(hosttest.Main(m, voice.ResetBoard))
}

// crashWhenAsked is a bug in this program, met when the file ask appears.
func crashWhenAsked(ask string) {
	for os.Remove(ask) != nil {
		time.Sleep(10 * time.Millisecond)
	}
	var nobodyMadeThisMap map[string]int
	nobodyMadeThisMap["x"] = 1
}

// fakeCandidate plays a downloaded release binary for the update smoke test.
// mode picks how it misbehaves: ok, badversion, failversion, failmodel, empty.
func fakeCandidate(mode string, args []string) int {
	if len(args) > 0 && args[0] == "-version" {
		switch mode {
		case "failversion":
			fmt.Println("crash")
			return 1
		case "badversion":
			fmt.Println("hello")
			return 0
		}
		fmt.Println("axon v9.9.9")
		return 0
	}
	switch mode {
	case "failmodel":
		fmt.Println("no model")
		return 1
	case "empty":
		return 0
	}
	fmt.Println("OK")
	return 0
}
