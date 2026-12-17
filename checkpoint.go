package axon

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Checkpoints: the deciding model chooses, in one tool call, which older tool
// results stay in context. See WORKING_CONTEXT.md.

const toolCheckpoint = "checkpoint"

// minCheckpointBytes is the smallest result worth deciding about: below it,
// the stub that would replace a block is about as long as the block.
const minCheckpointBytes = 400

// maxCheckpointNote caps one note; a note is a line, not a summary.
const maxCheckpointNote = 300

// CheckpointRecord is one applied checkpoint, kept for audit and display.
type CheckpointRecord struct {
	// At is the newest block id when the checkpoint was taken.
	At     string `json:"at"`
	Forced bool   `json:"forced,omitempty"`
	// Before and After are estimated context tokens.
	Before  int      `json:"before"`
	After   int      `json:"after"`
	Kept    []string `json:"kept,omitempty"`
	Trimmed []string `json:"trimmed,omitempty"`
	Dropped []string `json:"dropped,omitempty"`
}

const checkpointDescription = `Mark which tool results stay in context and which become one-line stubs. Every older result not kept is replaced by a stub naming its id (with your note, if given); recall <id> returns the original.
- keep {id}: the whole result stays.
- keep {id, lines}: only those lines stay, e.g. "120-180, 300-310". For read results the numbers are file line numbers; for a read of several files, also give path. For other results they count the result's lines from 1.
- notes {id, note}: one line with what was learned and where (file:line).
User messages, the newest messages and unresolved failures always stay.`

type checkpointArgs struct {
	Keep  []keepEntry `json:"keep"`
	Notes []noteEntry `json:"notes"`
}

type keepEntry struct {
	ID    string `json:"id"`
	Lines string `json:"lines"`
	Path  string `json:"path"`
}

type noteEntry struct {
	ID   string `json:"id"`
	Note string `json:"note"`
}

// The checkpoint call is made by whichever model decides, and models write
// the same intent several ways. A shape that cannot be read as intended fails
// the whole call, so these accept what models were seen to send: {"id":"m12"},
// "m12", "m12: 40-85" for keep; {"id":"m12","note":"x"}, "m12: x" for notes;
// and notes as a {"m12":"x"} object. Ids and lines are still validated
// against the candidates by applyCheckpoint.

var entryPrefix = regexp.MustCompile(`^\s*#?(m\d+)\s*(?:[:\-–—=,]\s*|\s+)?(.*)$`)

func (k *keepEntry) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		g := entryPrefix.FindStringSubmatch(s)
		if g == nil {
			return fmt.Errorf("keep entry %q does not start with a block id", s)
		}
		k.ID, k.Lines = g[1], strings.TrimSpace(g[2])
		return nil
	}
	type plain keepEntry
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*k = keepEntry(p)
	return nil
}

func (n *noteEntry) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		g := entryPrefix.FindStringSubmatch(s)
		if g == nil {
			return fmt.Errorf("note %q does not start with a block id", s)
		}
		n.ID, n.Note = g[1], strings.TrimSpace(g[2])
		return nil
	}
	type plain noteEntry
	var p plain
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	*n = noteEntry(p)
	return nil
}

func (a *checkpointArgs) UnmarshalJSON(b []byte) error {
	var raw struct {
		Keep  json.RawMessage `json:"keep"`
		Notes json.RawMessage `json:"notes"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*a = checkpointArgs{}
	if len(raw.Keep) > 0 && string(raw.Keep) != "null" {
		var one keepEntry
		if err := json.Unmarshal(raw.Keep, &a.Keep); err != nil {
			if json.Unmarshal(raw.Keep, &one) != nil {
				return fmt.Errorf("keep: %w", err)
			}
			a.Keep = []keepEntry{one}
		}
	}
	// Notes are optional: a shape that cannot be read loses the notes, never
	// the checkpoint.
	if len(raw.Notes) > 0 && string(raw.Notes) != "null" {
		if err := json.Unmarshal(raw.Notes, &a.Notes); err != nil {
			a.Notes = nil
			var one noteEntry
			if json.Unmarshal(raw.Notes, &one) == nil && one.ID != "" {
				a.Notes = []noteEntry{one}
				return nil
			}
			var byID map[string]string
			if json.Unmarshal(raw.Notes, &byID) != nil {
				return nil
			}
			ids := make([]string, 0, len(byID))
			for id := range byID {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			for _, id := range ids {
				a.Notes = append(a.Notes, noteEntry{ID: id, Note: byID[id]})
			}
		}
	}
	return nil
}

// checkpointOutcome is what applyCheckpoint did, in block ids.
type checkpointOutcome struct {
	kept, trimmed, dropped []string
	ignored                []string
}

func (o checkpointOutcome) report(before, after int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Checkpoint applied: ~%d → ~%d tokens. Kept %d, trimmed %d, dropped %d (recall any id for the original).",
		before, after, len(o.kept), len(o.trimmed), len(o.dropped))
	for _, line := range o.ignored {
		b.WriteString("\nignored: " + line)
	}
	return b.String()
}

// checkpointTrigger is the context size that forces a checkpoint now: an
// explicit trigger_tokens if the session set one, otherwise the usual share of
// model.context_limit. When no ceiling is configured at all (0, no budget) the
// share is taken of the historical default ceiling — the ceiling is a cap on a
// request, not a request to stop tidying, and the size that tidying aims at is
// the same 32K it has always been. The trigger cuts bloat, never a working set
// the model chose to keep.
func (a *Agent) checkpointTrigger() int {
	trigger := a.settings.Pruner.SafeTrigger(a.limit())
	if trigger == 0 && a.settings.Model.ContextLimit != nil && *a.settings.Model.ContextLimit == 0 {
		// No ceiling was asked for, so nothing follows from it: take the share
		// of the size a config that says nothing would have been held to.
		trigger = a.settings.Pruner.SafeTrigger(ResolveContextLimit(DefaultContextLimit))
	}
	if trigger == 0 {
		return 0
	}
	if grown := a.keptTokens + a.settings.Pruner.GrowthTokens; a.keptTokens > 0 && grown > trigger {
		return grown
	}
	return trigger
}

// viewTokens estimates the next request with the agent's current tools.
func (a *Agent) viewTokens() int {
	n, err := requestInputTokens(Request{Messages: a.session.ContextMessages(a.settings.Pruner.ContextWindow()), Tools: toolSpecs(a.tools)}, modelName(a.model))
	if err != nil {
		return 0
	}
	return n
}

func hasTool(tools []Tool, name string) bool {
	for _, t := range tools {
		if t.Name == name {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Line selection
// ---------------------------------------------------------------------------

var (
	gutterLine  = regexp.MustCompile(`^(\d+)\t`)
	sectionLine = regexp.MustCompile(`^=== (.+?)(?: \(from line \d+\))? ===$`)
	rangeSpec   = regexp.MustCompile(`^(\d+)(?:\s*-\s*(\d+))?$`)
)
