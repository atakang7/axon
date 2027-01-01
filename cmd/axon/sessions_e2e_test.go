package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	axon "github.com/atakang7/axon/v2/runtime"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/plug/files"
)

// fakeClickHouse is the sessions and the files table of a ClickHouse that can be
// switched off: it keeps every row it was given, as the real one does until it
// merges.
type fakeClickHouse struct {
	srv   *httptest.Server
	mu    sync.Mutex
	off   bool
	last  int64
	rows  []chatRow
	files []fileRow
}

type fileRow struct{ Path, Body string }

type chatRow struct {
	Source, ID, Body string
	stamp            int64
}

func newFakeClickHouse(t *testing.T) *fakeClickHouse {
	t.Helper()
	f := &fakeClickHouse{}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeClickHouse) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.off {
		http.Error(w, "off", http.StatusServiceUnavailable)
		return
	}
	q, p := r.URL.Query().Get("query"), r.URL.Query()
	if strings.HasPrefix(q, "INSERT INTO ailog.raw ") {
		for d := json.NewDecoder(r.Body); ; {
			var row chatRow
			if d.Decode(&row) != nil {
				return
			}
			f.last = max(f.last+1, time.Now().UnixMilli())
			row.stamp = f.last
			f.rows = append(f.rows, row)
		}
	}
	if strings.HasPrefix(q, "INSERT INTO ailog.files ") {
		for d := json.NewDecoder(r.Body); ; {
			var row fileRow
			if d.Decode(&row) != nil {
				return
			}
			f.files = append(f.files, row)
		}
	}
	if strings.Contains(q, "FROM ailog.files") {
		newest := map[string]string{}
		for _, row := range f.files {
			if strings.HasPrefix(row.Path, p.Get("param_p")) {
				newest[row.Path] = row.Body
			}
		}
		for _, path := range slices.Sorted(maps.Keys(newest)) {
			_ = json.NewEncoder(w).Encode(map[string]string{"body": newest[path]})
		}
		return
	}
	if !strings.Contains(q, "FROM ailog.raw") {
		_, _ = io.Copy(io.Discard, r.Body)
		return
	}
	newest := map[string]chatRow{}
	for _, row := range f.rows {
		id := p.Get("param_i")
		switch {
		case row.Source != p.Get("param_s") || id != "" && row.ID != id:
		case strings.HasPrefix(q, "SELECT body"):
			if at := p.Get("param_c"); at == "" || at == fmt.Sprint(row.stamp) {
				newest[row.ID] = row
			}
		case id != "":
			fmt.Fprintln(w, row.stamp)
		case p.Get("param_since") == "" || fmt.Sprint(row.stamp) > p.Get("param_since"):
			newest[row.ID] = row
		}
	}
	for _, row := range newest {
		if strings.HasPrefix(q, "SELECT body") {
			fmt.Fprint(w, row.Body)
		} else {
			fmt.Fprintf(w, "%s\t%d\t0\t%s\n", row.ID, row.stamp, row.ID)
		}
	}
}

// filesWritten counts the rows ever written below prefix.
func (f *fakeClickHouse) filesWritten(prefix string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, row := range f.files {
		if strings.HasPrefix(row.Path, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeClickHouse) turn(off bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.off = off
}

// saved waits until the newest copy of some session holds every word.
func (f *fakeClickHouse) saved(t *testing.T, words ...string) {
	t.Helper()
	var have string
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		f.mu.Lock()
		newest := map[string]string{}
		for _, r := range f.rows {
			newest[r.ID] = r.Body
		}
		f.mu.Unlock()
		have = fmt.Sprintf("%d sessions", len(newest))
		for _, body := range newest {
			if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(body, w) }) {
				return
			}
		}
	}
	t.Fatalf("no session in the database holds %q (%s)", words, have)
}

// window is `axon -acp` as our chat in VS Code runs it: a real process.
type window struct {
	t     *testing.T
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines chan map[string]any
	seen  []string
	id    string // of the session
}

// openWindow starts one on the machine whose data lives in data.
func openWindow(t *testing.T, data string) *window {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	w := &window{t: t, cmd: exec.Command(self, "-acp"), lines: make(chan map[string]any, 4096)}
	pids := t.TempDir()
	t.Cleanup(func() { waitGone(pids) })
	w.cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+pids, "AXON_DATA_DIR="+data)
	w.cmd.Stderr = os.Stderr
	w.in, _ = w.cmd.StdinPipe()
	out, err := w.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.cmd.Process.Kill(); _ = w.cmd.Wait() })
	go func() {
		defer close(w.lines)
		s := bufio.NewScanner(out)
		s.Buffer(nil, 16<<20)
		for s.Scan() {
			var m map[string]any
			if json.Unmarshal(s.Bytes(), &m) == nil {
				w.lines <- m
			}
		}
	}()
	file := filepath.Join(data, "sessions", filepath.Base(files.Path(axon.Settings{})))
	wd, _ := os.Getwd()
	w.ask("hello", "initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{"_meta": map[string]any{"axon": map[string]any{}}}})
	w.ask("open", "session/new", map[string]any{"cwd": wd, "mcpServers": []any{}, "_meta": map[string]any{"axon": map[string]any{"path": file}}})
	return w
}

func (w *window) ask(id, method string, params any) {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	_, _ = w.in.Write(append(b, '\n'))
}

// until reads what the window shows until ok accepts a line.
func (w *window) until(what string, ok func(line map[string]any, raw string) bool) map[string]any {
	w.t.Helper()
	timeout := time.After(15 * time.Second)
	for {
		select {
		case l, open := <-w.lines:
			if !open {
				w.t.Fatalf("the window closed before %s; it showed:\n%s", what, strings.Join(w.seen, "\n"))
			}
			raw, _ := json.Marshal(l)
			w.seen = append(w.seen, string(raw[:min(len(raw), 300)]))
			if ok(l, string(raw)) {
				return l
			}
		case <-timeout:
			w.t.Fatalf("no %s; the window showed:\n%s", what, strings.Join(w.seen, "\n"))
		}
	}
}

// ready waits for the session to be open and returns it.
func (w *window) ready() (session map[string]any) {
	w.t.Helper()
	l := w.until("open session", func(l map[string]any, _ string) bool { return l["id"] == "open" })
	back, ok := l["result"].(map[string]any)
	if !ok {
		w.t.Fatalf("the session did not open: %v", l["error"])
	}
	w.id = back["sessionId"].(string)
	state := back["_meta"].(map[string]any)["axon"].(map[string]any)["state"]
	return state.(map[string]any)["session"].(map[string]any)
}

func (w *window) send(text string) {
	w.ask(text, "session/prompt", map[string]any{"sessionId": w.id, "prompt": []any{map[string]any{"type": "text", "text": text}}})
}

func (w *window) say(text string) {
	w.t.Helper()
	w.send(text)
	l := w.until("answer to "+text, func(l map[string]any, _ string) bool { return l["id"] == text })
	if l["error"] != nil {
		w.t.Fatalf("%q ended with %v", text, l["error"])
	}
}

func (w *window) close() {
	w.t.Helper()
	_ = w.in.Close()
	for range w.lines {
	}
	_ = w.cmd.Wait()
}

func newSessionEnv(t *testing.T) (*hosttest.Env, *fakeClickHouse) {
	t.Helper()
	e, db := hosttest.New(t), newFakeClickHouse(t)
	e.WriteAgent(t, "provider: fake\nmodel: m1\nrecords:\n  clickhouse: "+db.srv.URL+"\n")
	return e, db
}

// An agent killed in the middle of a tool call goes on from the last step it
// finished: that step is not lost, and is not done again.
func TestKilledAgentGoesOn(t *testing.T) {
	e, _ := newSessionEnv(t)
	if runtime.GOOS != "windows" {
		t.Setenv("PATH", "/usr/bin:/bin")
	}
	done, began := filepath.Join(e.Work, "done.txt"), filepath.Join(e.Work, "began.txt")
	var after string
	e.LLM.Script(func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		all := string(raw)
		switch {
		case body["tools"] == nil:
			return []string{hosttest.TextChunk("Two steps"), hosttest.UsageChunk(5, 5)}
		case strings.Contains(all, "go on"):
			after = all
			return []string{hosttest.TextChunk("Going on."), hosttest.UsageChunk(5, 5)}
		case strings.Contains(all, `"tool_call_id":"first"`):
			return []string{hosttest.ToolChunk("second", "bash", `{"command":"echo began > began.txt; sleep 30"}`), hosttest.UsageChunk(5, 5)}
		}
		args, _ := json.Marshal(map[string]string{"path": done, "content": "once"})
		return []string{hosttest.ToolChunk("first", "write_file", string(args)), hosttest.UsageChunk(5, 5)}
	})
	data := filepath.Join(e.Root, "data")
	w := openWindow(t, data)
	id := w.ready()["id"]
	w.send("do both steps")
	for end := time.Now().Add(15 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(began); err == nil {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("the second step never began; the window showed %d lines", len(w.lines))
		}
	}
	_ = w.cmd.Process.Kill()
	_ = w.cmd.Wait()

	w = openWindow(t, data)
	if s := w.ready(); s["id"] != id {
		t.Fatalf("a killed agent came back as session %v, not %v", s["id"], id)
	}
	w.say("go on")
	for _, want := range []string{"do both steps", `"tool_call_id":"first"`, `"tool_call_id":"second"`, "may not have run"} {
		if !strings.Contains(after, want) {
			t.Errorf("the model was not told %q again:\n%s", want, after)
		}
	}
	w.close()
}

// With the database gone in the middle of a job the job ends well, and the
// session is complete there once it is back, whoever is still running.
func TestSessionCatchesUpWhenDatabaseIsBack(t *testing.T) {
	e, db := newSessionEnv(t)
	data := filepath.Join(e.Root, "data")

	w := openWindow(t, data)
	w.ready()
	w.say("said with the database on")
	db.turn(true)
	w.say("said with the database off")
	w.close()
	db.turn(false)
	w = openWindow(t, data) // nothing is said: opening is enough
	w.ready()
	db.saved(t, "said with the database on", "said with the database off")

	db.turn(true)
	w.say("said while it was off again")
	time.Sleep(100 * time.Millisecond) // it tries, and cannot
	db.turn(false)
	db.saved(t, "said with the database off", "said while it was off again")
	w.close()
}

// A run that ends before its session was copied leaves the copy to a process of
// its own.
func TestCopyOutlivesAShortRun(t *testing.T) {
	e, db := newSessionEnv(t)
	t.Setenv("AXON_TEST_COPY_DELAY", "1h")
	w := openWindow(t, filepath.Join(e.Root, "data"))
	w.ready()
	w.say("said just before the end")
	w.close()
	db.saved(t, "said just before the end")
}

// The same session open on two machines: one of them is told, and what each
// said is kept.
func TestSameSessionOnTwoMachines(t *testing.T) {
	e, db := newSessionEnv(t)
	here, there := filepath.Join(e.Root, "here"), filepath.Join(e.Root, "there")

	w := openWindow(t, here)
	id := w.ready()["id"]
	w.say("begun here")
	w.close()
	db.saved(t, "begun here")

	a, b := openWindow(t, here), openWindow(t, there)
	a.ready()
	if s := b.ready(); s["id"] != id || s["turn"] != 1.0 {
		t.Fatalf("the other machine opened session %v at turn %v, not %v at turn 1", s["id"], s["turn"], id)
	}
	a.say("then said here")
	db.saved(t, "begun here", "then said here")
	b.say("then said there")
	db.saved(t, "begun here", "then said there")
	db.saved(t, "begun here", "then said here")                           // still there
	if !strings.Contains(strings.Join(b.seen, "\n"), "another machine") { // the copy may be quicker than the answer
		b.send("one more there")
		b.until("word of the other machine", func(_ map[string]any, raw string) bool {
			return strings.Contains(raw, "another machine")
		})
	}
	a.close()
	b.close()
}

// A session that cannot be read is reported and kept.
func TestUnreadableSessionIsReportedAndKept(t *testing.T) {
	e, _ := newSessionEnv(t)
	file := filepath.Join(e.Root, "data", "sessions", "mine.json")
	t.Setenv("AXON_SESSION_PATH", file)
	e.WriteFile(t, file, `{"id":"1","messages":[{"role":"user","content":"precious`)
	w := openWindow(t, filepath.Join(e.Root, "data"))
	kept := ""
	w.until("word of the unreadable session", func(_ map[string]any, raw string) bool {
		files, _ := filepath.Glob(filepath.Join(filepath.Dir(file), "mine*"))
		for _, f := range files {
			if b, _ := os.ReadFile(f); strings.Contains(string(b), "precious") {
				kept = filepath.Base(f)
			}
		}
		return kept != "" && strings.Contains(raw, kept) && strings.Contains(raw, "could not be read")
	})
	w.close()

	// One that is there but cannot be opened at all is never written over.
	locked := filepath.Join(e.Root, "data", "sessions", "locked.json")
	e.WriteFile(t, filepath.Join(locked, "x"), "x")
	t.Setenv("AXON_SESSION_PATH", locked)
	w = openWindow(t, filepath.Join(e.Root, "data"))
	if l := w.until("answer", func(l map[string]any, _ string) bool { return l["id"] == "open" }); l["error"] == nil {
		t.Error("axon started over a session it could not open")
	}
	w.close()
}
