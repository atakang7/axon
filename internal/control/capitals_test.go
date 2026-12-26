package control

import (
	"context"
	"testing"
)

// The I of an English keyboard is the capital of a Turkish ı, too.
func TestAWorkerIsReachedInAnyCapitals(t *testing.T) {
	m := NewManager("pc", func(context.Context, SpawnSpec, string) (WorkerHandle, error) {
		return hearing{make(chan string, 9)}, nil
	})
	st, err := m.Spawn(t.Context(), SpawnSpec{Name: "kapı", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, said := range []string{"KAPI", "kapi", "Kapı"} {
		if w, err := m.resolve(said); err != nil || w.state.ID != st.ID {
			t.Errorf("%q is nobody: %v", said, err)
		}
	}
	if err := m.Stop(t.Context(), "KAPI"); err != nil {
		t.Error(err)
	}
}

func TestAProjectIsSeenInATitleInAnyCapitals(t *testing.T) {
	list := []Project{{Name: "ışık", Path: "/p/isik"}, {Name: "shop", Path: "/p/shop"}}
	for _, title := range []string{"main.go - IŞIK", "IŞIK: zsh", "ışık - editor"} {
		if p, ok := ProjectIn(title, list); !ok || p.Path != "/p/isik" {
			t.Errorf("%q speaks of %+v", title, p)
		}
	}
}
