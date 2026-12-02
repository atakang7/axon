package axon

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Write side of the memory track: when a turn that changed files ends, the
// brother (the frontier chat that agreed the contract and watched the run)
// distills at most five lessons that should change how a future task is
// done. Only lessons go in; the run's own details stay with the run.

const learnPrompt = "The run is over. From this run only, write at most 5 durable lessons that should change how a FUTURE, different task is done (a mistake to avoid, a rule that worked, a quality bar that mattered). No details of this task, no praise. One per line, exactly: kind | key | lesson\nkind is rule or lesson; key is 2-4 kebab-case words; lesson is one sentence under 40 words. If nothing is worth keeping, answer NONE."

func (a *Agent) brotherTool() string {
	for _, t := range a.tools {
		if isBrotherTool(t.Name) {
			return t.Name
		}
	}
	return ""
}

// parseLessons reads "kind | key | lesson" lines.
func parseLessons(reply string) []MemoryRecord {
	var out []MemoryRecord
	for _, line := range strings.Split(reply, "\n") {
		parts := strings.Split(strings.Trim(strings.TrimSpace(line), "-*• "), "|")
		if len(parts) != 3 {
			continue
		}
		kind := strings.ToLower(strings.TrimSpace(parts[0]))
		key := strings.ToLower(strings.TrimSpace(parts[1]))
		text := strings.TrimSpace(parts[2])
		if (kind != "rule" && kind != "lesson") || key == "" || len(strings.Fields(text)) < 4 {
			continue
		}
		out = append(out, MemoryRecord{Kind: kind, Key: key, Text: text})
		if len(out) == 5 {
			break
		}
	}
	return out
}

// learn asks the brother for the run's lessons and stores them. It returns
// how many were stored.
func (a *Agent) learn(ctx context.Context) int {
	name := a.brotherTool()
	if a.memory == nil || name == "" || !a.session.verification().wrote {
		return 0
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	args, _ := json.Marshal(map[string]any{"prompt": learnPrompt})
	var tc ToolCall
	tc.ID, tc.Function.Name, tc.Function.Arguments = "memory-learn", name, string(args)
	res := a.runTool(ctx, tc)
	if councilUnanswered(res) {
		return 0
	}
	n := 0
	for _, r := range parseLessons(res.Content) {
		r.Scope, r.Source, r.Evidence = "project:"+a.memoryProject, "brother", "run lesson"
		if _, err := a.memory.Add(ctx, r); err == nil {
			n++
		}
	}
	return n
}
