package axon

// tools_test.go — shared test fakes for the internal/tools test suite.
//
// Per the package's own design contract (tools.go), a tool depends only on
// the narrow Workspace/Plan interfaces it declares, never on *Session
// directly. That is what makes these fakes possible in a handful of lines
// each, and it is itself the thing worth protecting: if a tool ever grew a
// dependency that these fakes could not satisfy, that would be a regression
// in the boundary, not just a missing test helper.

import (
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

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

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newTestSession(t *testing.T) *Session {
	t.Helper()
	t.Setenv("AXON_SESSION_PATH", filepath.Join(t.TempDir(), "session.json"))
	return LoadOrCreateSession()
}
