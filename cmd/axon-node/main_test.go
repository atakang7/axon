package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// TestMain lets the test binary be axon-node itself.
func TestMain(m *testing.M) {
	if os.Getenv("AXON_TEST_NODE") != "" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestTheNodeAnswers(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	exe, _ := os.Executable()
	cmd := exec.CommandContext(ctx, exe, "-name", "box", "-folder", t.TempDir(), "-listen", addr, "-tailscale=false")
	home := t.TempDir()
	cmd.Env = append(os.Environ(), "AXON_TEST_NODE=1", "HOME="+home, "USERPROFILE="+home, "XDG_CONFIG_HOME="+home)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()

	for ctx.Err() == nil {
		if resp, err := http.Get("http://" + addr + "/status"); err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 || !strings.Contains(string(b), "box") {
				t.Fatalf("%d %s", resp.StatusCode, b)
			}
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("it never answered")
}
