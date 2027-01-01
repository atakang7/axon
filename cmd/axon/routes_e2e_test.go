package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon/control"
)

// call makes one request to the daemon and returns the status and the body.
func (p *axonEnvProcess) call(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, p.url+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	res, err := daemonRoad(t).Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// Every address the daemon answers at, asked of the real program: what it is
// for works, and a wrong request is refused in words instead of breaking it.
func TestEveryDaemonRoute(t *testing.T) {
	e := hosttest.New(t)
	t.Setenv("AXON_ENVS", "off")
	if runtime.GOOS == "windows" {
		t.Setenv("PATH", filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0`))
	} else {
		t.Setenv("PATH", "/usr/bin:/bin")
	}
	folder := filepath.Join(e.Root, "projects") // not where the daemon was started
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	d := startAxonEnv(t, folder)

	want := func(t *testing.T, method, path, body string, code int, has string) string {
		t.Helper()
		got, out := d.call(t, method, path, body)
		if got != code || !strings.Contains(out, has) {
			t.Fatalf("%s %s %s\n got %d %.400s\nwant %d with %q", method, path, body, got, out, code, has)
		}
		return out
	}

	t.Run("files", func(t *testing.T) {
		want(t, "POST", "/put?path=in/note.txt", "hello", 200, `"bytes":5`)
		if b, _ := os.ReadFile(filepath.Join(folder, "in", "note.txt")); string(b) != "hello" {
			t.Fatalf("the file on disk says %q", b)
		}
		// The same short name reads back what it wrote.
		want(t, "POST", "/fetch", `{"path":"in/note.txt"}`, 200, "hello")
		abs, _ := json.Marshal(map[string]string{"path": filepath.Join(folder, "in", "note.txt")})
		want(t, "POST", "/fetch", string(abs), 200, "hello")
		want(t, "POST", "/fetch", `{"path":"in"}`, 400, "not a file")
		want(t, "POST", "/fetch", `{"path":"nothing.txt"}`, 404, "")
		want(t, "POST", "/fetch", `{}`, 400, "need path")
		want(t, "POST", "/put", "x", 400, "need path")
	})

	t.Run("commands", func(t *testing.T) {
		want(t, "GET", "/status", "", 200, `"here"`)
		want(t, "POST", "/exec", `{"command":"echo ready"}`, 200, "ready")
		want(t, "POST", "/exec", `{"command":" "}`, 400, "need command")
		want(t, "POST", "/exec", `nonsense`, 400, "need command")
		want(t, "POST", "/mount", `{"share":"not-a-share"}`, 400, "need share")
	})

	t.Run("mirror", func(t *testing.T) {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		_ = w.WriteHeader(&tar.Header{Name: "a.txt", Mode: 0o644, Size: 3, ModTime: time.Now()})
		_, _ = w.Write([]byte("abc"))
		_ = w.Close()
		want(t, "POST", "/mirror/in?ws=proj-1", b.String(), 200, `"files":1`)
		want(t, "POST", "/mirror/manifest?ws=proj-1", "", 200, "a.txt")
		want(t, "POST", "/mirror/out", `{"ws":"proj-1","files":["a.txt"]}`, 200, "abc")
		want(t, "POST", "/mirror/manifest?ws=../../etc", "", 400, "bad workspace")
		want(t, "POST", "/mirror/in?ws=..", "", 400, "bad workspace")
	})

	t.Run("terminals", func(t *testing.T) {
		want(t, "POST", "/agents/register", `{"id":"here:1","cwd":"/x/shop","busy":true}`, 200, `"shop"`)
		want(t, "GET", "/agents", "", 200, "here:1")
		want(t, "POST", "/agents/register", `{}`, 400, "need agent id")
		want(t, "POST", "/agents/nobody/cmd", `{"text":"hi"}`, 404, "not found")
		want(t, "DELETE", "/agents/here:1", "", 204, "")
		if _, out := d.call(t, "GET", "/agents", ""); strings.Contains(out, "here:1") {
			t.Fatalf("still listed: %s", out)
		}
	})

	t.Run("agents over ACP", func(t *testing.T) {
		events := d.listen(t, control.ACPPath)
		cp := &control.HTTPClient{BaseURL: d.url, HTTP: daemonRoad(t)}
		ctx := t.Context()
		st, err := cp.Spawn(ctx, control.SpawnSpec{Name: "one", InitialPrompt: "say ok"})
		if err != nil || st.Name != "one" {
			t.Fatalf("spawn: %+v %v", st, err)
		}
		events.reads(t, string(control.EventTurnDone))
		if got, err := cp.Get(ctx, st.ID); err != nil || got.LastReply != "ok" {
			t.Fatalf("get: %+v %v", got, err)
		}
		m2 := "fake/m2"
		if got, err := cp.Configure(ctx, st.ID, control.ConfigPatch{Model: &m2}); err != nil || !strings.Contains(got.Model, "m2") {
			t.Fatalf("configure: %+v %v", got, err)
		}
		if _, err := cp.Send(ctx, st.ID, control.SendRequest{Prompt: "again"}); err != nil {
			t.Fatalf("send: %v", err)
		}
		events.reads(t, string(control.EventTurnDone))
		if _, err := cp.Send(ctx, st.ID, control.SendRequest{Prompt: " "}); err == nil {
			t.Fatal("empty prompt must fail")
		}
		if err := cp.Interrupt(ctx, st.ID); err != nil {
			t.Fatalf("interrupt: %v", err)
		}
		if err := cp.Stop(ctx, st.ID); err != nil {
			t.Fatalf("stop: %v", err)
		}
		if _, err := cp.Get(ctx, "nobody"); err == nil {
			t.Fatal("unknown agent must fail")
		}
		want(t, "POST", control.ACPPath, `nonsense`, 200, "-32700")
	})

	t.Run("nothing else", func(t *testing.T) {
		want(t, "GET", "/v1/nothing", "", 404, "")
	})
}

// daemonStream is one open event stream.
type daemonStream chan string

func (p *axonEnvProcess) listen(t *testing.T, path string) daemonStream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, _ := http.NewRequestWithContext(ctx, "GET", p.url+path, nil)
	res, err := daemonRoad(t).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	s := make(daemonStream, 999)
	go func() {
		defer res.Body.Close()
		for sc := bufio.NewScanner(res.Body); sc.Scan(); {
			s <- sc.Text()
		}
	}()
	return s
}

func (s daemonStream) reads(t *testing.T, words string) {
	t.Helper()
	timeout := time.After(20 * time.Second)
	var got []string
	for {
		select {
		case l := <-s:
			if strings.Contains(l, words) {
				return
			}
			got = append(got, l)
		case <-timeout:
			t.Fatalf("the stream never said %q, only %.900q", words, got)
		}
	}
}
