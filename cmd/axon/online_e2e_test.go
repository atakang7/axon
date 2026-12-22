package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// The real daemon and a worker that needs the internet, which goes away in
// the middle of the work. Nobody is asked and nobody is blamed: when it is
// back, the same worker finishes.
func TestWorkWaitsForTheInternet(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the worker is a shell script")
	}
	e := newCLIEnv(t)
	t.Setenv("AXON_ENVS", "off")
	net1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	seen := make(chan struct{})
	var once sync.Once
	go func() {
		for {
			c, err := net1.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
			once.Do(func() { close(seen) })
		}
	}()
	t.Setenv("AXON_RELEASE_API", "http://"+net1.Addr().String())
	cut, told := filepath.Join(e.work, "cut"), filepath.Join(e.work, "told")
	e.writeFile(t, filepath.Join(e.bin, "claude"), `#!/bin/sh
{ echo "$@"; [ -t 0 ] || cat; } >> '`+told+`'
if [ ! -e '`+cut+`' ]; then
  while [ ! -e '`+cut+`' ]; do sleep 0.05; done
  echo '{"type":"result","is_error":true,"result":"Connection error."}'; exit 1
fi
echo '{"type":"result","result":"The shop is ready."}'
`)
	if err := os.Chmod(filepath.Join(e.bin, "claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	d := startAxonEnv(t, e.work)
	c := &control.HTTPClient{BaseURL: d.url}
	ctx := context.Background()
	a, err := c.Spawn(ctx, control.SpawnSpec{Name: "shop", Runner: "claude", InitialPrompt: "build the shop"})
	if err != nil {
		t.Fatal(err)
	}
	until := func(what string, ok func(control.AgentState) bool) {
		t.Helper()
		var st control.AgentState
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(30 * time.Millisecond) {
			if st, err = c.Get(ctx, a.ID); err == nil && ok(st) {
				return
			}
		}
		t.Fatalf("%s: %+v %v", what, st, err)
	}
	select {
	case <-seen:
	case <-time.After(10 * time.Second):
		t.Fatal("nobody looked whether the connection is up")
	}
	time.Sleep(100 * time.Millisecond)
	_ = net1.Close()
	e.writeFile(t, cut, "")
	until("it does not wait", func(st control.AgentState) bool { return st.CurrentStep == "waiting for the connection" })

	net2, err := net.Listen("tcp", net1.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer net2.Close()
	until("it does not go on", func(st control.AgentState) bool {
		return st.Status == control.StatusIdle && st.LastSummary == "The shop is ready." && st.Runner == "claude"
	})
	b, _ := os.ReadFile(told)
	if !strings.Contains(string(b), "The connection was lost in the middle of this") {
		t.Errorf("the worker was told %q", b)
	}
}
