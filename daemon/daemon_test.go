package daemon

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
	devicetools "github.com/atakang7/axon/v2/daemon/tools"
)

func TestEnvDaemonExecFetchAndAuth(t *testing.T) {
	src := filepath.Join(t.TempDir(), "spec.txt")
	os.WriteFile(src, []byte("hello"), 0o644)
	d := &Daemon{Name: "box"}
	addr := serveDaemon(t, d)

	local := t.TempDir()
	e := &client.Envs{Addrs: []string{addr}, Keys: d.Keys, Local: local}
	ctx := context.Background()

	all := e.Discover(ctx) // a real daemon on the test machine may answer too
	if !slices.ContainsFunc(all, func(st client.Status) bool { return st.Name == "box" }) {
		t.Fatalf("discover: %+v", all)
	}
	out, code, err := e.Exec(ctx, "box", "echo hi", t.TempDir(), 60)
	if err != nil || code != 0 || !strings.Contains(out, "hi") {
		t.Fatalf("exec: %q %d %v", out, code, err)
	}
	if _, code, _ = e.Exec(ctx, "box", "exit 3", "", 10); code != 3 {
		t.Fatalf("exit code %d", code)
	}
	wait := "sleep 30" // the same word in sh and PowerShell
	if out, code, _ = e.Exec(ctx, "box", wait, "", 1); code == 0 || !strings.Contains(out, "past its limit of 1 s") {
		t.Fatalf("a command that was cut off does not say so: %q %d", out, code)
	}
	n, err := e.Fetch(ctx, "box", src, "docs/spec.txt")
	if got, _ := os.ReadFile(filepath.Join(local, "docs", "spec.txt")); err != nil || n != 5 || string(got) != "hello" {
		t.Fatalf("fetch: %d %v %q", n, err, got)
	}
	tool := devicetools.Tools(e)[1]
	args, _ := json.Marshal(map[string]any{"env": "box", "command": "echo tool", "dir": t.TempDir()})
	if res, err := tool.Fn(ctx, args); err != nil || !strings.Contains(res, "[box exit 0]") {
		t.Fatalf("tool: %q %v", res, err)
	}
}

func TestServeEnvSaysWhenPortTaken(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	err := Serve(context.Background(), &Daemon{Name: "x", Keys: keysOf(t, "x")}, ln.Addr().String())
	if err == nil || !strings.Contains(err.Error(), "another daemon") {
		t.Fatalf("got %v", err)
	}
}

func TestFindOffSkipsTheProbe(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	if client.Find(context.Background(), keysOf(t, "x"), t.TempDir()) != nil {
		t.Fatal("AXON_ENVS=off still turned environments on")
	}
}

func TestDaemonsFindEachOtherThroughCheckIns(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	pc, lab := &Daemon{Name: "pc"}, &Daemon{Name: "lab"}
	pcAddr, labAddr := serveDaemon(t, pc), serveDaemon(t, lab)
	pcPort := portOf(pcAddr)
	approve(t, lab.Keys, pc.Keys)

	// The pc checks in with the lab; a check-in from loopback is this machine,
	// so stand in a caller from elsewhere.
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	req.RemoteAddr = "100.98.12.102:5555"
	req.Header.Set(client.CheckInHeader, pcPort)
	lab.Handler().ServeHTTP(httptest.NewRecorder(), as(t, pc.Keys, req))

	if got := lab.status().Seen; len(got) != 1 || got[0] != "100.98.12.102:"+pcPort {
		t.Fatalf("lab seen = %v", got)
	}

	// A loopback check-in, or one with no port, is not listed.
	req = httptest.NewRequest(http.MethodGet, "/status", nil)
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set(client.CheckInHeader, pcPort)
	lab.Handler().ServeHTTP(httptest.NewRecorder(), as(t, pc.Keys, req))
	if got := lab.status().Seen; len(got) != 1 {
		t.Fatalf("loopback check-in listed: %v", got)
	}

	// Discover follows seen one hop: point the lab's seen at the real pc server.
	lab.mu.Lock()
	lab.seen = map[string]time.Time{pcAddr: time.Now()}
	lab.mu.Unlock()
	all := (&client.Envs{Addrs: []string{labAddr}, Keys: pc.Keys}).Discover(context.Background())
	if !slices.ContainsFunc(all, func(st client.Status) bool { return st.Name == "pc" }) {
		t.Fatalf("pc not found through the lab: %+v", all)
	}
}

func TestAnOldAxonIsToldToRestart(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	d := &Daemon{Name: "x", Keys: keysOf(t, "x")}
	go http.Serve(tls.NewListener(door{ln}, d.Keys.ServerTLS()), d.Handler())
	resp, err := http.Post("http://"+ln.Addr().String()+"/status", "text/plain", strings.NewReader(strings.Repeat("x", 9000)))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	said, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusUpgradeRequired || string(said) != oldCaller {
		t.Fatalf("%d %q", resp.StatusCode, said)
	}
}
