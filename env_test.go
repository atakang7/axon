package axon

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestEnvDaemonExecFetchAndAuth(t *testing.T) {
	src := filepath.Join(t.TempDir(), "spec.txt")
	os.WriteFile(src, []byte("hello"), 0o644)
	d := &EnvDaemon{Name: "box", Token: "t0k"}
	srv := httptest.NewServer(d.Handler())
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	local := t.TempDir()
	e := &Envs{Addrs: []string{addr}, Local: local}
	ctx := context.Background()

	all := e.Discover(ctx) // a real daemon on the test machine may answer too
	if !slices.ContainsFunc(all, func(st EnvStatus) bool { return st.Name == "box" }) {
		t.Fatalf("discover: %+v", all)
	}
	out, code, err := e.Exec(ctx, "box", "echo hi", t.TempDir(), 10)
	if err != nil || code != 0 || !strings.Contains(out, "hi") {
		t.Fatalf("exec: %q %d %v", out, code, err)
	}
	if _, code, _ = e.Exec(ctx, "box", "exit 3", "", 10); code != 3 {
		t.Fatalf("exit code %d", code)
	}
	n, err := e.Fetch(ctx, "box", src, "docs/spec.txt")
	if got, _ := os.ReadFile(filepath.Join(local, "docs", "spec.txt")); err != nil || n != 5 || string(got) != "hello" {
		t.Fatalf("fetch: %d %v %q", n, err, got)
	}
	tool := e.Tools()[1]
	args, _ := json.Marshal(map[string]any{"env": "box", "command": "echo tool", "dir": t.TempDir()})
	if res, err := tool.Fn(ctx, args); err != nil || !strings.Contains(res, "[box exit 0]") {
		t.Fatalf("tool: %q %v", res, err)
	}
}

func TestEnvTrustsLoopbackAndTailnetOnly(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:5": true, "[::1]:5": true, "100.117.47.78:5": true,
		"192.168.1.9:5": false, "8.8.8.8:5": false, "100.128.0.1:5": false, "junk": false,
	} {
		if got := trustedPeer(addr); got != want {
			t.Errorf("trustedPeer(%s) = %v", addr, got)
		}
	}
	d := &EnvDaemon{Name: "box", Token: "t0k"}
	for token, want := range map[string]int{"": 403, "nope": 403, "t0k": 400} {
		req := httptest.NewRequest("POST", "/exec", strings.NewReader("{}"))
		req.RemoteAddr = "192.168.1.9:5"
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		d.Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("token %q from LAN: %d, want %d (%s)", token, rec.Code, want, rec.Body)
		}
	}
}

func TestServeEnvSaysWhenPortTaken(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	err := ServeEnv(context.Background(), &EnvDaemon{Name: "x"}, ln.Addr().String())
	if err == nil || !strings.Contains(err.Error(), "another daemon") {
		t.Fatalf("got %v", err)
	}
}

func TestFindEnvsOffSkipsTheProbe(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	if FindEnvs(context.Background(), t.TempDir()) != nil {
		t.Fatal("AXON_ENVS=off still turned environments on")
	}
}

// A daemon on a busy machine answers late. The agent that starts then still
// knows the other machines.
func TestABusyDaemonIsStillFound(t *testing.T) {
	h := (&EnvDaemon{Name: "lab"}).Handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(900 * time.Millisecond)
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()
	t.Setenv("AXON_ENVS", strings.TrimPrefix(srv.URL, "http://"))
	if FindEnvs(context.Background(), t.TempDir()) == nil {
		t.Fatal("not found")
	}
}

// After an update the daemon starts again. An agent that starts in that moment
// finds the other machines once it is back.
func TestAnAgentStartedDuringARestartKnowsTheOthers(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	t.Setenv("AXON_ENVS", addr)
	t.Setenv("AXON_ENV_LISTEN", addr)
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if FindEnvs(context.Background(), t.TempDir()) != nil {
		t.Fatal("a machine that never had a daemon offers the others")
	}
	if err := os.MkdirAll(EnvStateDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	e := FindEnvs(context.Background(), t.TempDir())
	if e == nil {
		t.Fatal("the agent will never know the others")
	}
	if ln, err = net.Listen("tcp", addr); err != nil {
		t.Skip("the address was taken: ", err)
	}
	srv := &http.Server{Handler: (&EnvDaemon{Name: "lab"}).Handler()}
	go srv.Serve(ln)
	defer srv.Close()
	if got := e.Discover(context.Background()); len(got) != 1 || got[0].Name != "lab" {
		t.Fatalf("after the restart it knows %+v", got)
	}
}

func TestDaemonsFindEachOtherThroughCheckIns(t *testing.T) {
	t.Setenv("AXON_ENVS", "off")
	pc := &EnvDaemon{Name: "pc"}
	pcSrv := httptest.NewServer(pc.Handler())
	defer pcSrv.Close()
	lab := &EnvDaemon{Name: "lab"}
	labSrv := httptest.NewServer(lab.Handler())
	defer labSrv.Close()
	labAddr := strings.TrimPrefix(labSrv.URL, "http://")
	_, pcPort, _ := net.SplitHostPort(strings.TrimPrefix(pcSrv.URL, "http://"))

	// The pc checks in with the lab; a check-in from loopback is this machine,
	// so stand in a tailnet caller.
	req := httptest.NewRequest(http.MethodGet, "/status", nil)
	req.RemoteAddr = "100.98.12.102:5555"
	req.Header.Set(envCheckInHeader, pcPort)
	lab.Handler().ServeHTTP(httptest.NewRecorder(), req)

	if got := lab.status().Seen; len(got) != 1 || got[0] != "100.98.12.102:"+pcPort {
		t.Fatalf("lab seen = %v", got)
	}

	// A loopback check-in, or one with no port, is not listed.
	req = httptest.NewRequest(http.MethodGet, "/status", nil)
	req.RemoteAddr = "127.0.0.1:1"
	req.Header.Set(envCheckInHeader, pcPort)
	lab.Handler().ServeHTTP(httptest.NewRecorder(), req)
	if got := lab.status().Seen; len(got) != 1 {
		t.Fatalf("loopback check-in listed: %v", got)
	}

	// Discover follows seen one hop: point the lab's seen at the real pc server.
	lab.mu.Lock()
	lab.seen = map[string]time.Time{strings.TrimPrefix(pcSrv.URL, "http://"): time.Now()}
	lab.mu.Unlock()
	all := (&Envs{Addrs: []string{labAddr}}).Discover(context.Background())
	if !slices.ContainsFunc(all, func(st EnvStatus) bool { return st.Name == "pc" }) {
		t.Fatalf("pc not found through the lab: %+v", all)
	}
}
