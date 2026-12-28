package axon

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/atakang7/axon/v2/internal/session"
)

// Another program holds the file of a talk: opening it must not cost the talk.
func TestATalkThatCannotBeReadIsNotOverwritten(t *testing.T) {
	cfg := baseConfig(t)
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	const old = `{"id":"1","messages":[{"role":"system","content":"s"},{"role":"user","content":"weeks of work"}]}`
	p := filepath.Join(t.TempDir(), "old.json")
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	release := holdFile(t, p)

	open := a.SessionPath()
	if err := a.SwitchSession(p); !errors.Is(err, session.ErrNotOpened) {
		t.Errorf("switching said %v", err)
	}
	if a.SessionPath() != open {
		t.Error("the open talk was left for one that could not be read")
	}
	s := LoadOrCreateSessionAt(p)
	s.Title = "new"
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}

	release()
	if b, err := os.ReadFile(p); err != nil || string(b) != old {
		t.Fatalf("the old talk is now %q, %v", b, err)
	}
	if err := a.SwitchSession(p); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(a.session.Messages, func(m Msg) bool { return m.Content == "weeks of work" }) {
		t.Fatal("the old talk came back without its words")
	}
}
