package ui

import (
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// A spoken request uses the same single turn as a typed one: it waits for a
// running turn and for an open list, keeps its order, and is shown.
func TestSpokenRequestsWaitTheirTurn(t *testing.T) {
	m := newTestModel(t)
	var busy []bool
	m.onBusy = func(b bool) { busy = append(busy, b) }

	m, cmd := step(t, m, spokenMsg{"first", func() {}})
	if !m.busy || !strings.Contains(printed(cmd), "first") {
		t.Fatal("a free terminal must start a spoken request and show it")
	}
	if !slices.Equal(busy, []bool{true, false}) {
		t.Errorf("busy = %v", busy)
	}
	m, cmd = step(t, m, spokenMsg{"second", func() {}})
	m, _ = step(t, m, spokenMsg{"third", func() {}})
	if cmd != nil || len(m.spoken) != 2 {
		t.Fatalf("a busy terminal started another turn: waiting %d", len(m.spoken))
	}
	m, cmd = step(t, m, turnDoneMsg{})
	if !m.busy || !strings.Contains(printed(cmd), "second") || len(m.spoken) != 1 {
		t.Fatalf("the next one did not start: waiting %d", len(m.spoken))
	}

	m.busy, m.pickingModel = false, true
	m, _ = step(t, m, elapsedTickMsg{})
	if m.busy {
		t.Fatal("a turn started under an open list")
	}
	m, _ = step(t, m, tea.KeyMsg{Type: tea.KeyEsc})
	if !m.busy || len(m.spoken) != 0 {
		t.Fatalf("closing the list did not let it run: waiting %d", len(m.spoken))
	}
}
