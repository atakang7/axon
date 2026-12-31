package axon

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// ---------------------------------------------------------------------------
// Capabilities
// ---------------------------------------------------------------------------

// Workspace is the directory a tool operates in, plus the ledger it records
// mutations to so they can be undone. Read, write, search and exec take this
// and nothing else — none of them can see the conversation.
type Workspace interface {
	// Dir is the absolute working directory commands run in.
	Dir() string
	// ResolvePath turns a possibly-relative path into an absolute one,
	// interpreted against Dir.
	ResolvePath(path string) string
	// RecordEdit stores the pre-edit contents of path so the write can be
	// reverted. The post-edit contents are not passed: reverting means writing
	// before back, and the file on disk already holds the new version.
	RecordEdit(path, before string)
}

// creationRecorder is a Workspace that can also record a write that creates
// a file, so undoing it removes the file instead of leaving it empty.
type creationRecorder interface {
	RecordCreate(path string)
}

// recordWrite records a write to abs whose previous contents were before;
// existed is false when the write creates the file.
func recordWrite(ws Workspace, abs, before string, existed bool) {
	if cr, ok := ws.(creationRecorder); ok && !existed {
		cr.RecordCreate(abs)
		return
	}
	ws.RecordEdit(abs, before)
}

// Plan is the task-tracking surface the task tool drives.
//
// The tool mutates the plan and is told what to do next; it cannot enumerate
// or re-read the plan. AdvanceTask returns the next step precisely so the tool
// can tell the model where it now is without gaining a reader for the whole
// structure. Rendering the plan into the prompt stays the runtime's job, so
// there is exactly one place that decides how a plan is presented.
type Plan interface {
	RegisterTask(goal string, steps []TaskStep) error
	AdvanceTask() (string, error)
	ReplanTask(goal string, steps []TaskStep) error
}

// ---------------------------------------------------------------------------
// Tool surface — public types and constants
// ---------------------------------------------------------------------------

const (
	toolRead       = "read_file"
	toolWrite      = "write_file"
	toolEdit       = "edit"
	toolExec       = "bash"
	toolBashOutput = "bash_output"
	toolKillShell  = "kill_shell"
	toolSearch     = "grep"
	toolGlob       = "glob"
	toolGoal       = "goal"
	toolTask       = "todo_write"
)

// isWriteTool reports whether a tool changes files.
func isWriteTool(name string) bool {
	return name == toolWrite || name == toolEdit || name == toolDelegate
}

// Mode constants. Required on write; optional with a default on read and
// search. One door per call.
const (
	readSlice   = "slice"
	readFull    = "full"
	readOutline = "outline"

	writeSave       = "save"
	writeReplaceStr = "replace_string"
	writeReplaceLn  = "replace_lines"
	writeInsertAt   = "insert_at_line"

	searchLiteral = "literal"
	searchRegex   = "regex"
)

// Catalog lists the built-in tools for the system prompt. Terse on purpose:
// the full per-mode documentation lives in each tool's Description, which the
// provider already sees through the tool schema, so repeating it here would
// pay for the same tokens twice on every single call.
//
// It lives in this package, rather than in the prompt builder, so that the
// names and the blurbs cannot drift apart from the tools they describe.
func Catalog() string {
	rows := []struct{ name, blurb string }{
		{toolRead, "Read files (slice / full) and list directories."},
		{toolWrite, "Write files (create / overwrite / replace / insert)."},
		{toolExec, "Execute commands (set run_in_background=true for servers and watchers)."},
		{toolBashOutput, "Read new output from a background shell (delta only)."},
		{toolKillShell, "Stop a background shell. Always clean up servers you started."},
		{toolSearch, "Search file contents (literal / regex)."},
		{toolTask, "Register a task objective."},
	}
	var b strings.Builder
	b.WriteString("# BUILT-IN TOOLS\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "\n%q — %s", r.name, r.blurb)
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// Schema helpers
// ---------------------------------------------------------------------------

type props = map[string]map[string]any

func obj(typ string, p props, required []string) map[string]any {

	m := map[string]any{"type": typ, "additionalProperties": false}
	if p != nil {
		mp := map[string]any{}
		for k, v := range p {
			mp[k] = v
		}
		m["properties"] = mp
	}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func arr(items map[string]any) map[string]any {

	return map[string]any{"type": "array", "items": items}
}

func strSchema(desc string) map[string]any {

	return map[string]any{"type": "string", "description": desc}
}

func intSchema(desc string) map[string]any {

	return map[string]any{"type": "integer", "description": desc}
}

func boolSchema(desc string) map[string]any {

	return map[string]any{"type": "boolean", "description": desc}
}

func enumSchema(desc string, values ...string) map[string]any {

	vs := make([]any, len(values))
	for i, v := range values {
		vs[i] = v
	}
	return map[string]any{"type": "string", "description": desc, "enum": vs}
}

// ---------------------------------------------------------------------------
// Shared utilities
// ---------------------------------------------------------------------------

// WriteFileAtomic writes atomically: tmp file in the same dir, then rename. The
// rename is atomic on POSIX, so a crash mid-write never leaves a half-written
// file at `path` — readers see either the old contents or the new, never a
// truncated mix. Same-dir tmp matters: cross-filesystem renames degrade to
// copy+unlink and lose the atomicity guarantee.
//
// File mode handling: if the destination already exists, its mode is preserved.
// New files default to 0644.
func WriteFileAtomic(path string, data []byte) error {
	return writeFileAtomicMode(path, data, 0o644)
}

// writeFileAtomicMode is WriteFileAtomic with the mode a new file gets.
func writeFileAtomicMode(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)

	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		mode = info.Mode().Perm()
	}

	tmp, err := os.CreateTemp(dir, ".axon-write-*")
	if err != nil {
		return err
	}

	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }

	// one error path: the first failure wins, the temp file always closes
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = atomicfile.Replace(tmpPath, path)
	}
	if err != nil {
		cleanup()
	}
	return err
}

// binaryFileRefusal sniffs the first 8KB of path for binary indicators. NUL
// bytes are the strong signal (compiled executables, archives, images). We
// also flag content that is not valid UTF-8 and has a high ratio of control
// bytes (excluding tab/CR/LF) — that catches binary formats that happen to
// have no NULs in their header, like some compressed streams.
//
// Refuse up front with a one-line message that names size, so the model can
// decide whether to use a deliberate tool (strings, hexdump via exec) instead.
func binaryFileRefusal(abs string) (string, bool) {
	f, err := os.Open(abs)
	if err != nil {
		return "", false
	}
	defer f.Close()
	var buf [8192]byte
	n, _ := f.Read(buf[:])
	if n == 0 {
		return "", false
	}
	sample := buf[:n]
	hasNUL := false
	ctrl := 0
	for _, b := range sample {
		switch {
		case b == 0:
			hasNUL = true
		case b < 0x09, b == 0x0B, b == 0x0C, (b > 0x0D && b < 0x20), b == 0x7F:
			ctrl++
		}
	}
	// Decision tree:
	//   NUL byte                                → binary (strong signal).
	//   ctrl-byte ratio > 10% of sample         → binary. Bytes like
	//       0x01..0x08 are technically valid single-byte ASCII per
	//       utf8.Valid, so we cannot rely on UTF-8 validity alone — a
	//       sample full of 0x01..0x08 still passes utf8.Valid but is
	//       obviously not text.
	//   invalid UTF-8 AND any ctrl bytes        → binary. Catches binary
	//       streams that happen to be sub-10% control but are clearly not
	//       text encodings.
	// Files that are valid UTF-8 with no control bytes — including Latin-1
	// content that happens to also be valid UTF-8 — pass through.
	binary := hasNUL || ctrl*100 > n*10 || (!utf8.Valid(sample) && ctrl > 0)
	if !binary {
		return "", false
	}
	fi, _ := f.Stat()
	size := int64(-1)
	if fi != nil {
		size = fi.Size()
	}
	return fmt.Sprintf("[binary file refused: %s (%d bytes). Loading binary content into context burns tokens with no value. If you need bytes, use exec with `strings`, `xxd`, or `file` deliberately.]", abs, size), true
}

// limitBuf is a write-capped buffer used to bound tool output size.
//
// It is mutex-guarded because os/exec writes into it from an internal copier
// goroutine. When a command is killed on timeout that goroutine can still be
// running while the caller reads the result, so an unguarded bytes.Buffer here
// is a live data race, not a theoretical one.
type limitBuf struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	remaining := b.limit - b.buf.Len()
	if remaining <= 0 {
		b.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		b.truncated = true
		b.buf.Write(p[:remaining])
		return len(p), nil
	}
	return b.buf.Write(p)
}

// snapshot returns what has been captured so far, and whether anything was
// dropped for exceeding the cap. Safe to call while writes are still arriving.
func (b *limitBuf) snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String(), b.truncated
}
