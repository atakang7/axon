package session

import (
	"testing"

	"github.com/atakang7/axon/v2/internal/model"
)

// TestSessionAssignIDsNoDuplicates verifies two-pass ID assignment when an
// unassigned message precedes an existing "m1" message.
func TestSessionAssignIDsNoDuplicates(t *testing.T) {
	s := &Session{
		Messages: []model.Msg{
			{Role: "user", Content: "unassigned first"},
			{Role: "assistant", Content: "already tagged", ID: "m1"},
			{Role: "user", Content: "unassigned second"},
		},
	}
	s.assignIDs()

	seen := map[string]bool{}
	for _, m := range s.Messages {
		if m.ID == "" {
			t.Fatalf("message still missing ID: %+v", m)
		}
		if seen[m.ID] {
			t.Fatalf("duplicate block ID %q in %+v", m.ID, s.Messages)
		}
		seen[m.ID] = true
	}
}
