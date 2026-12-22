package control

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/state"
)

func TestWorkThatCannotBeSavedIsSaidOnceAndSavedLater(t *testing.T) {
	was := saveAgain
	saveAgain = [2]time.Duration{10 * time.Millisecond, 10 * time.Millisecond}
	defer func() { saveAgain = was }()
	dir := filepath.Join(t.TempDir(), "state")
	st, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager("pc", nil)
	if err := m.EnablePersistence(st); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	said := func() (n int) {
		cards, _ := m.ListCards(t.Context(), false)
		for _, c := range cards {
			if strings.HasPrefix(c.Headline, "I can't save on this computer") {
				n++
			}
		}
		return n
	}
	for range 3 {
		if _, err := m.PublishCard(t.Context(), WorkCard{Headline: "The shop is blue."}); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(200 * time.Millisecond)
	if said() != 1 {
		t.Errorf("said %d times, want once", said())
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		m.persistMu.Lock()
		saved := m.unsaved == nil
		m.persistMu.Unlock()
		if saved {
			break
		}
		if time.Now().After(end) {
			t.Fatal("not saved once there was room again")
		}
	}
	if snap, err := st.LoadSnapshot(); err != nil || !strings.Contains(string(snap.Cards), "The shop is blue.") {
		t.Errorf("saved %s, %v", snap.Cards, err)
	}
}
