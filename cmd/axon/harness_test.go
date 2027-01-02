package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/agents/voice"
	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/coder/host/hosttest"
	envcli "github.com/atakang7/axon/v2/daemon/cli"
	devicetools "github.com/atakang7/axon/v2/daemon/tools"
	"github.com/atakang7/axon/v2/plug/clickhouse"
	axon "github.com/atakang7/axon/v2/runtime"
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

// TestMain lets the test binary be axon itself: with AXON_TEST_PIDS set it is,
// and leaves its process number in that folder.
func TestMain(m *testing.M) {
	// Agents made by a test are nobody's to see.
	host.Announce = func(string) func(axon.Activity) { return nil }
	if dir := os.Getenv("AXON_TEST_PIDS"); dir != "" {
		_ = os.WriteFile(filepath.Join(dir, fmt.Sprint(os.Getpid())), []byte(os.Getenv(envcli.ChildEnv)), 0o600)
		// Written here as well: a busy PC takes a while to get to the child.
		host.Outlives = func(pid int) { _ = os.WriteFile(filepath.Join(dir, fmt.Sprint(pid)), nil, 0o600) }
		if os.Getenv("AXON_TEST_NO_CALL_LIMIT") != "" {
			voice.DisableCallLimits()
		}
		if out := os.Getenv("AXON_TEST_PROFILE"); out != "" && os.Getenv(envcli.ChildEnv) == "1" {
			go profileFor(out, 25*time.Second)
		}
		if os.Getenv(envcli.ChildEnv) == "1" {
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
