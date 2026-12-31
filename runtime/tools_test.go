package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// tools_test.go — shared test fakes for the internal/tools test suite.
//
// Per the package's own design contract (tools.go), a tool depends only on
// the narrow Workspace/Plan interfaces it declares, never on *Session
// directly. That is what makes these fakes possible in a handful of lines
// each, and it is itself the thing worth protecting: if a tool ever grew a
// dependency that these fakes could not satisfy, that would be a regression
// in the boundary, not just a missing test helper.

// fakeWorkspace is the four-line Workspace fake the design invites. It backs
// onto a real directory (always a t.TempDir() in callers) so path resolution
// and file operations are exercised for real; only the edit ledger is faked,
// because asserting what a tool recorded is easier against a plain slice than
// against a live *Session.
type fakeWorkspace struct {
	dir string

	mu    sync.Mutex
	edits []recordedEdit
}

type recordedEdit struct {
	path, before string
}

func newFakeWorkspace(dir string) *fakeWorkspace { return &fakeWorkspace{dir: dir} }

func (w *fakeWorkspace) Dir() string { return w.dir }

func (w *fakeWorkspace) ResolvePath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(w.dir, p)
}

func (w *fakeWorkspace) RecordEdit(path, before string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.edits = append(w.edits, recordedEdit{path, before})
}

func (w *fakeWorkspace) editsSnapshot() []recordedEdit {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]recordedEdit, len(w.edits))
	copy(out, w.edits)
	return out
}

// fakePlan is the four-line Plan fake. It exists so the task tool's write-only
// contract (J9) can be asserted directly: this fake never returns anything a
// caller could query — it only records what was written and returns
// caller-configured advance results.
type fakePlan struct {
	mu sync.Mutex

	registerCalls int
	lastGoal      string
	lastSteps     []TaskStep
	registerErr   error

	advanceResult string
	advanceErr    error
	advanceCalls  int

	replanCalls int
	replanErr   error
}

func (p *fakePlan) RegisterTask(goal string, steps []TaskStep) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.registerCalls++
	p.lastGoal = goal
	p.lastSteps = steps
	return p.registerErr
}

func (p *fakePlan) AdvanceTask() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.advanceCalls++
	return p.advanceResult, p.advanceErr
}

func (p *fakePlan) ReplanTask(goal string, steps []TaskStep) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.replanCalls++
	p.lastGoal = goal
	p.lastSteps = steps
	return p.replanErr
}

// testLimits returns a Limits with every timeout cut to sub-second so
// the suite never waits on the production defaults (30s exec, 30s search).
// Individual tests override only the fields their behaviour depends on.
func testLimits() Limits {
	return Limits{
		ReadLines:    200,
		ReadMaxBytes: 2 * 1024 * 1024,

		ExecTimeout:      2 * time.Second,
		ExecMaxTimeout:   5 * time.Second,
		ExecOutputBytes:  12000,
		ExecTailLines:    50,
		ExecMaxTailLines: 500,

		BashOutputMaxBytes: 32 * 1024,

		SearchTimeout:     2 * time.Second,
		SearchMaxMatches:  100,
		SearchOutputBytes: 12000,
	}
}

// WriteFileAtomic is the single choke point every write mode goes through, and
// it is the whole basis of the /undo contract: a torn write would mean Undo
// restores garbage. A new file must land at the conventional 0644 so scripts
// the agent writes are not silently created world-writable or unreadable.
func TestWriteFileAtomicCreatesNewFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "new.txt")

	if err := WriteFileAtomic(path, []byte("hello")); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(data) != "hello" {
		t.Fatalf("content = %q, want %q", data, "hello")
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0644 {
		t.Fatalf("mode = %o, want 0644", fi.Mode().Perm())
	}
}

// A rewrite must not silently change a file's mode. If it did, every edit to
// an executable script (a git hook, a build wrapper) would quietly strip its
// execute bit and break the next invocation with no error anywhere.
func TestWriteFileAtomicPreservesExistingMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "script.sh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho old\n"), 0755); err != nil {
		t.Fatalf("seed file: %v", err)
	}

	if err := WriteFileAtomic(path, []byte("#!/bin/sh\necho new\n")); err != nil {
		t.Fatalf("WriteFileAtomic: %v", err)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0755 {
		t.Fatalf("mode after rewrite = %o, want 0755 preserved", fi.Mode().Perm())
	}
}

// A leftover .axon-write-* temp file is a symptom the rename-based atomicity
// is leaking: it means either the happy path forgets to clean up, or a failure
// path bails out before removing its scratch file, both of which would litter
// a workspace the agent is editing.
func TestWriteFileAtomicLeavesNoTempFiles(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "f.txt")
		if err := WriteFileAtomic(path, []byte("x")); err != nil {
			t.Fatalf("WriteFileAtomic: %v", err)
		}
		assertNoTempFiles(t, dir)
	})

	t.Run("failure", func(t *testing.T) {
		dir := t.TempDir()
		// Make the destination itself a non-empty directory: the rename onto
		// it fails (a file cannot be renamed over a directory), which forces
		// WriteFileAtomic down its rename-failure cleanup path after the tmp
		// file already exists.
		target := filepath.Join(dir, "target")
		if err := os.MkdirAll(target, 0755); err != nil {
			t.Fatalf("mkdir target: %v", err)
		}
		if err := os.WriteFile(filepath.Join(target, "inner.txt"), []byte("x"), 0644); err != nil {
			t.Fatalf("seed inner file: %v", err)
		}

		if err := WriteFileAtomic(target, []byte("y")); err == nil {
			t.Fatal("WriteFileAtomic succeeded renaming a file onto an existing non-empty directory")
		}
		assertNoTempFiles(t, dir)
	})
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".axon-write-") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

// A destination whose parent directory does not exist must fail outright
// rather than attempt a partial write — there is nowhere for the tmp file to
// even land.
func TestWriteFileAtomicMissingParentDirErrors(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "does", "not", "exist", "f.txt")

	if err := WriteFileAtomic(path, []byte("x")); err == nil {
		t.Fatal("WriteFileAtomic succeeded into a missing parent dir")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("partial write landed at %s", path)
	}
}

// binaryFileRefusal is the gate that stops a compiled binary or an image from
// being paged straight into the model's context at full token cost. A NUL
// byte is the strongest, cheapest signal, so it must trip the refusal on its
// own regardless of anything else in the sample.
func TestBinaryFileRefusalNUL(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bin.dat")
	content := append([]byte("PK\x03\x04"), 0)
	content = append(content, []byte("trailer")...)
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatalf("seed file: %v", err)
	}

	msg, refused := binaryFileRefusal(path)
	if !refused {
		t.Fatal("NUL byte did not trigger refusal")
	}
	if !strings.Contains(msg, path) {
		t.Fatalf("refusal message missing path: %q", msg)
	}
	if !strings.Contains(msg, strconv.Itoa(len(content))) {
		t.Fatalf("refusal message missing byte size %d: %q", len(content), msg)
	}
}

// Some binary formats (certain compressed streams) contain no NUL in their
// header, so a high ratio of control bytes has to be its own trigger — without
// it those formats would sail through as "text".
func TestBinaryFileRefusalControlByteRatio(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ctrl.dat")
	// 4 control bytes (0x01) in 20 total = 20%, comfortably over the 10%
	// threshold, no NUL anywhere, and still valid UTF-8 (0x01 is valid ASCII).
	content := []byte("\x01\x01\x01\x01aaaaaaaaaaaaaaaa")
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatalf("seed file: %v", err)
	}

	if _, refused := binaryFileRefusal(path); !refused {
		t.Fatal(">10% control bytes with no NUL should be refused")
	}
}

// Invalid UTF-8 alone is not enough (Latin-1 text is invalid UTF-8 and is
// legitimate text); it only trips the refusal combined with at least one
// control byte, which is the signature of an actual binary stream.
func TestBinaryFileRefusalInvalidUTF8PlusControlBytes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "mixed.dat")
	// 0x80 alone is not valid UTF-8 continuation-without-lead-byte; paired
	// with one control byte (0x01) at a ratio well under 10%, this only trips
	// the "invalid UTF-8 AND any control bytes" branch.
	content := append([]byte{0x01, 0x80}, []byte(strings.Repeat("a", 100))...)
	if err := os.WriteFile(path, content, 0644); err != nil {
		t.Fatalf("seed file: %v", err)
	}

	if _, refused := binaryFileRefusal(path); !refused {
		t.Fatal("invalid UTF-8 plus a control byte should be refused")
	}
}

// The refusal must stay out of the way of ordinary text — including the
// control bytes (tab, CR, LF) that appear in totally normal files — an empty
// file, and a path that does not exist (read returns before any sniffing).
func TestBinaryFileRefusalPassesTextThrough(t *testing.T) {
	dir := t.TempDir()
	cases := map[string]string{
		"plain.txt": "hello, world\nsecond line\n",
		"tabs.txt":  "col1\tcol2\r\nrow1\trow2\r\n",
		"empty.txt": "",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte(content), 0644); err != nil {
				t.Fatalf("seed file: %v", err)
			}
			if _, refused := binaryFileRefusal(path); refused {
				t.Fatalf("%s: plain text was refused as binary", name)
			}
		})
	}

	t.Run("nonexistent", func(t *testing.T) {
		if _, refused := binaryFileRefusal(filepath.Join(dir, "missing.txt")); refused {
			t.Fatal("a nonexistent path should not be refused (os.Open fails, sniff never runs)")
		}
	})
}

// limitBuf is what stands between a runaway command and an unbounded output
// string. It must still report the full byte count to the writer even past
// the cap: os/exec's Write contract requires n == len(p) on success, and
// returning a short count makes exec.Cmd.Run itself fail with a spurious
// "short write" error instead of the command's real exit status.
func TestLimitBufCapsAndReportsFullWriteCount(t *testing.T) {
	b := &limitBuf{limit: 5}

	n, err := b.Write([]byte("hello world"))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n != len("hello world") {
		t.Fatalf("n = %d, want %d (full len(p), or os/exec treats this as a short write)", n, len("hello world"))
	}

	got, truncated := b.snapshot()
	if got != "hello" {
		t.Fatalf("snapshot = %q, want %q", got, "hello")
	}
	if !truncated {
		t.Fatal("truncated should be true once the cap is exceeded")
	}

	// A further write past the cap keeps reporting truncated and the buffer
	// does not grow past the limit.
	n2, err := b.Write([]byte("more"))
	if err != nil || n2 != 4 {
		t.Fatalf("second write: n=%d err=%v, want n=4 err=nil", n2, err)
	}
	got2, truncated2 := b.snapshot()
	if got2 != "hello" || !truncated2 {
		t.Fatalf("snapshot after second write = (%q, %v), want (%q, true)", got2, truncated2, "hello")
	}
}

// os/exec writes into limitBuf from an internal copier goroutine that can
// still be running after a command is killed, concurrently with the caller
// reading the result. This is a live data race, not a theoretical one — the
// comment on limitBuf says so explicitly — so it must survive -race with
// concurrent writers and a concurrent reader.
func TestLimitBufConcurrentWritesAndSnapshotRace(t *testing.T) {
	b := &limitBuf{limit: 1024}
	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				b.Write([]byte("xyz"))
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 100; j++ {
			b.snapshot()
		}
	}()
	wg.Wait()

	got, _ := b.snapshot()
	if len(got) > 1024 {
		t.Fatalf("snapshot len = %d, want <= limit 1024", len(got))
	}
}

// tailN is what keeps a chatty command's output bounded to what the model
// asked for, while still telling it how much was hidden so it knows to ask
// for more if the hidden part matters.
func TestTailN(t *testing.T) {
	t.Run("keeps last N lines and reports hidden count", func(t *testing.T) {
		out, hidden := tailN("a\nb\nc\nd\n", 2)
		if out != "c\nd" {
			t.Fatalf("out = %q, want %q", out, "c\nd")
		}
		if hidden != 2 {
			t.Fatalf("hidden = %d, want 2", hidden)
		}
	})

	t.Run("input at or under N lines is returned unchanged with hidden 0", func(t *testing.T) {
		in := "a\nb"
		out, hidden := tailN(in, 5)
		if out != in {
			t.Fatalf("out = %q, want unchanged %q", out, in)
		}
		if hidden != 0 {
			t.Fatalf("hidden = %d, want 0", hidden)
		}
	})
}

// Catalog() is what the model reads to learn its tool surface; the actual
// tool constructors are what agent/setup.go binds. If the two ever drift —
// someone renames a tool's Name in its constructor but forgets Catalog(), or
// vice versa — the prompt would describe a tool the model can never
// successfully call. This compares Catalog() against the names the
// constructors in this package actually produce, not against a second
// hardcoded list that could drift right alongside it.
func TestCatalogMatchesActualToolNames(t *testing.T) {
	ws := newFakeWorkspace(t.TempDir())
	lim := testLimits()
	shells := NewBackgroundShells()
	defer shells.KillAll()
	plan := &fakePlan{}

	built := []Tool{
		ReadTool(ws, lim),
		WriteTool(ws),
		ExecTool(ws, shells, lim),
		BashOutputTool(shells, lim),
		KillShellTool(shells, DefaultLimits()),
		SearchTool(ws, lim),
		TaskTool(plan),
	}

	catalog := Catalog()
	re := regexp.MustCompile(`"([a-z_]+)"`)
	found := re.FindAllStringSubmatch(catalog, -1)

	cataloged := make(map[string]int, len(found))
	for _, m := range found {
		cataloged[m[1]]++
	}

	seen := map[string]bool{}
	for _, tool := range built {
		if seen[tool.Name] {
			t.Fatalf("constructor list has duplicate name %q", tool.Name)
		}
		seen[tool.Name] = true
		if cataloged[tool.Name] != 1 {
			t.Fatalf("Catalog() names %q %d times, want exactly 1 (built tool names: %v)", tool.Name, cataloged[tool.Name], seen)
		}
	}
	if len(cataloged) != len(built) {
		t.Fatalf("Catalog() lists %d names, want %d matching the constructors: %v", len(cataloged), len(built), cataloged)
	}
}

// Every default tool, one micro call each, real implementations, timed.
// A tool call that is slow or broken compounds over a whole run.
func TestEveryDefaultToolWorksFast(t *testing.T) {
	sess := newTestSession(t)
	dir := t.TempDir()
	sess.Cwd = dir
	shells := NewBackgroundShellsAt(filepath.Join(t.TempDir(), "bg"))
	tools := map[string]Tool{}
	allTools, err := resolveBuiltins(sess, shells, DefaultLimits(), AllBuiltins())
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range allTools {
		tools[tl.Name] = tl
	}
	call := func(name, args, want string, max time.Duration) string {
		t.Helper()
		tl, ok := tools[name]
		if !ok {
			t.Fatalf("%s missing from default tools", name)
		}
		s := time.Now()
		out, err := tl.Fn(context.Background(), json.RawMessage(args))
		d := time.Since(s)
		t.Logf("%-12s %6.2fs err=%v out=%.120q", name, d.Seconds(), err, out)
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !strings.Contains(out, want) {
			t.Errorf("%s: want %q in %q", name, want, out)
		}
		if d > max {
			t.Errorf("%s took %v (max %v)", name, d, max)
		}
		return out
	}
	sec := time.Second
	call("write_file", `{"path":"a.html","content":"<h1>hello axon</h1>\n"}`, "", sec)
	call("read_file", `{"path":"a.html"}`, "hello axon", sec)
	call("edit", `{"path":"a.html","old_string":"hello","new_string":"bye"}`, "", sec)
	call("read_file", `{"path":"a.html"}`, "bye axon", sec)
	call("grep", `{"pattern":"bye"}`, "a.html", 3*sec)
	call("glob", `{"pattern":"*.html"}`, "a.html", sec)
	call("bash", `{"command":"echo hi-from-bash"}`, "hi-from-bash", 5*sec)
	bg := call("bash", `{"command":"echo started; sleep 30","run_in_background":true}`, "", 3*sec)
	m := regexp.MustCompile(`shell_id:\s*(\S+)`).FindStringSubmatch(bg)
	if m == nil {
		t.Fatalf("no shell id in %q", bg)
	}
	id := m[1]
	deadline := time.Now().Add(3 * time.Second)
	var bgOut string
	for {
		bgOut = call("bash_output", `{"shell_id":"`+id+`","until":"started"}`, "", sec)
		if strings.Contains(bgOut, "started") || time.Now().After(deadline) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(bgOut, "started") {
		t.Errorf("bash_output: want %q in %q", "started", bgOut)
	}
	call("kill_shell", `{"shell_id":"`+id+`"}`, "", 3*sec)
	call("screenshot", `{"target":"a.html","wait_ms":100}`, "desktop.png", 10*sec)
}

// TestToolBench runs every default tool 10 times on a heavy workspace
// (2,000 files, 40 MB) and prints the average. Opt in: AXON_TOOLBENCH=1.
func TestToolBench(t *testing.T) {
	if os.Getenv("AXON_TOOLBENCH") == "" {
		t.Skip("set AXON_TOOLBENCH=1")
	}
	sess := newTestSession(t)
	dir := t.TempDir()
	sess.Cwd = dir
	line := strings.Repeat("func handler(w http.ResponseWriter, r *http.Request) { log.Println(r.URL) }\n", 260)
	for i := 0; i < 2000; i++ {
		p := filepath.Join(dir, fmt.Sprintf("pkg%02d/sub%d/file%04d.go", i%40, i%5, i))
		os.MkdirAll(filepath.Dir(p), 0o755)
		body := line
		if i%97 == 0 {
			body += "// NEEDLE_TOKEN here\n"
		}
		os.WriteFile(p, []byte(body), 0o644)
	}
	big := strings.Repeat("row,alpha,beta,gamma,delta,epsilon,zeta,eta,theta\n", 100000) // ~5 MB
	os.WriteFile(filepath.Join(dir, "big.csv"), []byte(big+"MARKER_END\n"), 0o644)
	// A 1600x1600 noisy PNG (~7 MB) so view_image does real work.
	img := image.NewRGBA(image.Rect(0, 0, 1600, 1600))
	for y := 0; y < 1600; y++ {
		for x := 0; x < 1600; x++ {
			img.Set(x, y, color.RGBA{uint8(x * y), uint8(x ^ y), uint8(x + y*7), 255})
		}
	}
	if f, err := os.Create(filepath.Join(dir, "shot.png")); err == nil {
		png.Encode(f, img)
		f.Close()
	}

	shells := NewBackgroundShellsAt(filepath.Join(t.TempDir(), "bg"))
	tools := map[string]Tool{}
	allTools, err := resolveBuiltins(sess, shells, DefaultLimits(), AllBuiltins())
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range allTools {
		tools[tl.Name] = tl
	}
	times := map[string][]time.Duration{}
	call := func(name, args string) string {
		tl, ok := tools[name]
		if !ok {
			t.Fatalf("%s missing", name)
		}
		s := time.Now()
		out, err := tl.Fn(context.Background(), json.RawMessage(args))
		times[name] = append(times[name], time.Since(s))
		if err != nil {
			t.Logf("%s err: %v", name, err)
		}
		return out
	}
	mb := strings.Repeat("x", 1<<20)
	shellID := regexp.MustCompile(`shell_id:\s*(\S+)`)
	for i := 0; i < 10; i++ {
		call("read_file", `{"path":"big.csv"}`)
		call("view_image", `{"path":"shot.png"}`)
		call("read_file", fmt.Sprintf(`{"path":"pkg%02d/sub%d/file%04d.go"}`, i%40, i%5, i))
		call("write_file", fmt.Sprintf(`{"path":"out/w%d.txt","content":"%s"}`, i, mb))
		call("edit", fmt.Sprintf(`{"path":"out/w%d.txt","old_string":"%s","new_string":"y"}`, i, strings.Repeat("x", 1<<20)))
		call("grep", `{"pattern":"NEEDLE_TOKEN"}`)
		call("glob", `{"pattern":"**/*.go"}`)
		call("bash", `{"command":"find . -name '*.go' | xargs cat | wc -l"}`)
		bg := call("bash", `{"command":"echo started; sleep 30","run_in_background":true}`)
		if m := shellID.FindStringSubmatch(bg); m != nil {
			call("bash_output", `{"shell_id":"`+m[1]+`"}`)
			call("kill_shell", `{"shell_id":"`+m[1]+`"}`)
		}
		todos := make([]string, 40)
		for k := range todos {
			todos[k] = fmt.Sprintf(`{"content":"step %d of the plan","status":"pending"}`, k)
		}
		call("todo_write", `{"todos":[`+strings.Join(todos, ",")+`]}`)
	}
	names := make([]string, 0, len(times))
	for n := range times {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		var sum, max time.Duration
		for _, d := range times[n] {
			sum += d
			if d > max {
				max = d
			}
		}
		fmt.Printf("BENCH %-12s n=%2d avg=%7.3fs max=%7.3fs\n", n, len(times[n]), (sum / time.Duration(len(times[n]))).Seconds(), max.Seconds())
	}
}
