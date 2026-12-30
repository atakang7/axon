package axon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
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
	prompt := learnPrompt
	if len(a.misses) > 0 {
		prompt += "\n\nThe runtime measured these misses in this run. Turn each into a rule that prevents it next time:\n- " + strings.Join(a.misses, "\n- ")
	}
	args, _ := json.Marshal(map[string]any{"prompt": prompt})
	var tc ToolCall
	tc.ID, tc.Function.Name, tc.Function.Arguments = "memory-learn", name, string(args)
	res := a.runTool(ctx, tc)
	if councilUnanswered(res) {
		return 0
	}
	n := 0
	for _, r := range parseLessons(res.Content) {
		r.Scope, r.Source, r.Evidence = "project:"+a.memoryProject, "brother", "run lesson"
		r.Episodes = []string{"session:" + a.session.ID}
		if _, err := a.memory.Add(ctx, r); err == nil {
			n++
		}
	}
	return n
}

// Outcome scoring: a memory that a judged run applied gains confidence when
// the judges pass the run and loses it when they fail it; one that keeps
// failing is retired. User records are never moved by a verdict.

var memoryID = regexp.MustCompile(`\bM\d{6,}\b`)

// Score moves one record's confidence; below 0.3 it is marked disputed.
func (s *MemoryStore) Score(id string, delta float32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.recs[id]
	if !ok || r.Source == "user" || !live(*r) {
		return false
	}
	c := *r
	c.Confidence += delta
	if c.Confidence > 1 {
		c.Confidence = 1
	}
	if c.Confidence < 0.3 {
		c.Status = "disputed"
	}
	s.put(&c)
	return s.appendLine(&c) == nil
}

// appliedMemory reads the IDs under "## Applied Memory" in the contract.
func appliedMemory(contractPath string) []string {
	b, err := os.ReadFile(contractPath)
	if err != nil {
		return nil
	}
	s := string(b)
	i := strings.Index(strings.ToLower(s), "## applied memory")
	if i < 0 {
		return nil
	}
	s = s[i:]
	if j := strings.Index(s[3:], "\n## "); j >= 0 {
		s = s[:j+3]
	}
	return memoryID.FindAllString(s, -1)
}

var (
	failWord = regexp.MustCompile(`(?i)\b(FAIL|FAILED|NOT YET|REJECT(ED)?)\b`)
	// "0 failed" and "no checks failed" are not failures.
	noFail   = regexp.MustCompile(`(?i)\b(0|no|none|zero|without)\s+((tests?|checks?|items?|criteria)\s+)?(FAIL(ED|S|URES?)?|REJECT(ED|IONS?)?)\b`)
	passWord = regexp.MustCompile(`(?i)\b(PASS(ED)?|AGREED|APPROVED?|SHIP IT)\b`)
)

// lastVerdict reads the last council result of the open run: +1 pass, -1
// fail, 0 none. Any failed check fails the run.
func (s *Session) lastVerdict() (int, string) {
	uses := toolUses(s)
	start := 0 // an earlier run was judged when it ended
	if runs := sessionRuns(s); len(runs) > 0 {
		start = runs[len(runs)-1].start
	}
	for i := len(s.Messages) - 1; i >= start; i-- {
		m := s.Messages[i]
		if m.Role != "tool" || !isCouncilTool(uses[m.ToolCallID].name) || councilUnanswered(m) {
			continue
		}
		switch {
		case failWord.MatchString(noFail.ReplaceAllString(m.Content, "")):
			return -1, m.Content
		case passWord.MatchString(m.Content):
			return 1, m.Content
		}
		// no verdict (a refusal, an error): look at the council call before it
	}
	return 0, ""
}

// judgeOutcome scores the applied memories by the verdict and saves the
// run as an episode. It returns the verdict.
func (a *Agent) judgeOutcome(ctx context.Context) int {
	v, text := a.session.lastVerdict()
	if a.memory == nil || v == 0 {
		return v
	}
	if c := a.settings.Review.Contract; c != "" {
		delta := float32(0.1)
		if v < 0 {
			delta = -0.15
		}
		for _, id := range appliedMemory(filepath.Join(a.session.Cwd, c)) {
			a.memory.Score(id, delta)
		}
	}
	verdict := "PASSED"
	if v < 0 {
		verdict = "FAILED"
	}
	task := ""
	for _, m := range a.session.Messages {
		if m.Role == "user" {
			task = cleanUserText(m.Content) // not the memory block injected into it
			break
		}
	}
	_, _ = a.memory.Add(ctx, MemoryRecord{
		Kind: "verdict", Key: "run-" + time.Now().Format("20060102-1504"),
		Scope: "project:" + a.memoryProject, Source: "judge", Evidence: "council verdict",
		Episodes: []string{"session:" + a.session.ID},
		Text:     verdict + ": " + oneLine(task, 160) + " — judges: " + oneLine(text, 300),
	})
	return v
}
