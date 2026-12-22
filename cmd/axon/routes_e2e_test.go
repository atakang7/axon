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
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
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
	res, err := http.DefaultClient.Do(req)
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
	e := newCLIEnv(t)
	t.Setenv("AXON_ENVS", "off")
	if runtime.GOOS == "windows" {
		t.Setenv("PATH", filepath.Join(os.Getenv("SystemRoot"), `System32\WindowsPowerShell\v1.0`))
	} else {
		t.Setenv("PATH", "/usr/bin:/bin")
	}
	folder := filepath.Join(e.root, "projects") // not where the daemon was started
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

	t.Run("agents", func(t *testing.T) {
		want(t, "POST", "/v1/agents/spawn", `{"check":{}}`, 400, "goal")
		events := d.listen(t, "/v1/events")
		out := want(t, "POST", "/v1/agents/spawn", `{"name":"one","initial_prompt":"say ok"}`, 200, `"one"`)
		var st control.AgentState
		if err := json.Unmarshal([]byte(out), &st); err != nil {
			t.Fatal(err)
		}
		events.reads(t, string(control.EventTurnDone))
		want(t, "GET", "/v1/agents/"+st.ID, "", 200, `"last_reply":"ok"`)
		want(t, "GET", "/v1/timeline?agent_id="+st.ID, "", 200, string(control.EventTurnDone))
		want(t, "PATCH", "/v1/agents/"+st.ID+"/config", `{"model":"fake/m2"}`, 200, "m2")
		want(t, "POST", "/v1/agents/"+st.ID+"/send", `{"prompt":"again"}`, 200, st.ID)
		events.reads(t, string(control.EventTurnDone))
		want(t, "POST", "/v1/agents/"+st.ID+"/send", `{"prompt":" "}`, 400, "")
		want(t, "POST", "/v1/agents/"+st.ID+"/interrupt", "", 204, "")
		want(t, "DELETE", "/v1/agents/"+st.ID, "", 204, "")
		want(t, "POST", "/v1/agents/nobody/send", `{"prompt":"hi"}`, 404, "")
		want(t, "GET", "/v1/agents/nobody", "", 404, "")
		want(t, "DELETE", "/v1/agents/nobody", "", 404, "")
		want(t, "POST", "/v1/agents/spawn", `nonsense`, 400, "invalid")
	})

	t.Run("results and feedback", func(t *testing.T) {
		news := d.listen(t, "/v1/feedback/news")
		page := filepath.Join(e.work, "page.html")
		e.writeFile(t, page, "<h1>shop</h1>")
		want(t, "POST", "/v1/cards", `{"id":"c1","headline":"The shop is ready"}`, 200, "c1")
		want(t, "POST", "/v1/cards", `{}`, 400, "headline")
		news.reads(t, "The shop is ready")
		want(t, "GET", "/v1/cards?open=1", "", 200, "The shop is ready")
		want(t, "POST", "/v1/focus", `{"card_id":"c1"}`, 200, "c1")
		want(t, "GET", "/v1/focus", "", 200, "The shop is ready")
		want(t, "GET", "/v1/artifact?path="+strings.ReplaceAll(filepath.ToSlash(page), " ", "%20"), "", 200, "shop")
		want(t, "GET", "/v1/artifact", "", 400, "need path")
		want(t, "POST", "/v1/cards/nothing/reply", `{"text":"x"}`, 404, "")
		want(t, "POST", "/v1/feedback", `{}`, 400, "")
		want(t, "POST", "/v1/feedback", `nonsense`, 400, "invalid")
		want(t, "POST", "/v1/feedback", `{"card_id":"c1","text":"darker","about":"the button"}`, 200, "Noted")
		if said, err := os.ReadFile(filepath.Join(e.userDir, "voice", "memory.json")); err != nil || !strings.Contains(string(said), `About \"The shop is ready\": darker (pointing at the button)`) {
			t.Errorf("Axon does not remember what was typed: %s %v", said, err)
		}
	})

	t.Run("everything the board asks for", func(t *testing.T) {
		_, page := d.call(t, "GET", "/board", "")
		asked := regexp.MustCompile(`api\([^,()]*, '([^']+)'(?: \+ encodeURIComponent\([^)]*\) \+ '([^']+)')?`).FindAllStringSubmatch(page, -1)
		if len(asked) < 10 {
			t.Fatalf("found only %d calls in the board", len(asked))
		}
		for _, a := range asked {
			path := "/v1/" + a[1]
			if strings.HasSuffix(path, "/") || strings.HasSuffix(path, "=") {
				path += "x" + a[2]
			}
			const none = "404 page not found"
			if _, out := d.call(t, "GET", path, ""); strings.Contains(out, none) {
				if _, out = d.call(t, "POST", path, "{}"); strings.Contains(out, none) {
					t.Errorf("the board asks for %s, which is not there", path)
				}
			}
		}
	})
	t.Run("timers", func(t *testing.T) {
		spawn := "/v1/agents/spawn"
		want(t, "POST", spawn, `{"kind":"timer","seconds":600,"name":"tea"}`, 200, `"tea"`)
		want(t, "GET", "/v1/agents", "", 200, "fires_at")
		want(t, "GET", "/v1/mesh/overview", "", 200, `"rings in `)
		want(t, "POST", spawn, `{"kind":"timer","name":"tea"}`, 400, "one second")
		want(t, "POST", spawn, `{"kind":"timer","seconds":9223372036854775807}`, 400, "one year")
		want(t, "DELETE", "/v1/agents/all", "", 204, "")
		want(t, "GET", "/v1/agents", "", 200, "fires_at") // stopping the work leaves timers
		want(t, "DELETE", "/v1/agents/the%20tea%20timer", "", 204, "")
		want(t, "DELETE", "/v1/agents/tea", "", 404, "")
	})

	t.Run("what it knows", func(t *testing.T) {
		want(t, "GET", "/v1/projects", "", 200, "")
		want(t, "PUT", "/v1/dossier", `{"category":"taste","key":"color","value":"blue"}`, 200, "blue")
		want(t, "GET", "/v1/dossier", "", 200, "blue")
		want(t, "DELETE", "/v1/dossier?category=taste&key=color", "", 200, "")
		want(t, "DELETE", "/v1/dossier?category=taste&key=color", "", 404, "no such entry")
		want(t, "GET", "/v1/peers", "", 200, "")
		want(t, "GET", "/v1/mesh/overview", "", 200, "")
		want(t, "GET", "/v1/peer/nowhere/agents", "", 404, "")
		want(t, "GET", "/board", "", 200, "<html")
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
	res, err := http.DefaultClient.Do(req)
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
