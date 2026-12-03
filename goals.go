package axon

import (
	"regexp"
	"strconv"
	"strings"
)

// Goals are the conversation's contract: what each user message asked for,
// when it counts as done, and how that is proven. Status is computed from the
// log, never taken from the agent's word. See GOALS.md.

// Goal is keyed by the ID of the user message that opened it.
type Goal struct {
	// Continues names an earlier goal this message refines; criteria then
	// live on that goal.
	Continues   string       `json:"continues,omitempty"`
	Criteria    []*Criterion `json:"criteria,omitempty"`
	Constraints []string     `json:"constraints,omitempty"`
}

// Criterion is one checkable statement of done.
type Criterion struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Source string `json:"source,omitempty"` // user | found | default | assumption
	// Oracle is the command whose output decides the criterion. Empty means
	// an observation, proven with an evidence block and quote.
	Oracle        string `json:"oracle,omitempty"`
	Expect        string `json:"expect,omitempty"`
	Baseline      string `json:"baseline,omitempty"`
	BaselineQuote string `json:"baseline_quote,omitempty"`
	// Since is the log length when the criterion was recorded, for the audit
	// trail; evidence validity depends on freshness (no write after it).
	Since        int       `json:"since"`
	Check        *Evidence `json:"check,omitempty"`
	Unverifiable string    `json:"unverifiable,omitempty"`
}

// Evidence cites a block and a quote that must appear in it.
type Evidence struct {
	ID    string `json:"id"`
	Quote string `json:"quote,omitempty"`
}

const (
	critOpen         = "open"
	critMet          = "met"
	critFailed       = "failed"
	critStale        = "stale"
	critUnverifiable = "unverifiable"
)

type critStatus struct {
	state    string
	evidence string
}

var exitCodeLine = regexp.MustCompile(`(?m)^exit_code: (-?\d+)`)

func execExitCode(content string) int {
	g := exitCodeLine.FindStringSubmatch(content)
	if g == nil {
		return -1
	}
	n, _ := strconv.Atoi(g[1])
	return n
}

func normalizeCommand(c string) string {
	return strings.Join(strings.Fields(c), " ")
}

// oracleMatches reports whether an exec command ran a criterion's oracle: the
// command contains the oracle, or the oracle is the command followed only by
// words of description. Agents write oracles like "go test ./... run in repo
// root" and then run "go test ./..." (seen live 2026-10-26); that is the same
// check. A remainder with a flag, a path or a shell operator is not prose: it
// names a different or narrower check, and does not match.
func oracleMatches(command, oracle string) bool {
	if oracle == "" {
		return false
	}
	if strings.Contains(command, oracle) {
		return true
	}
	rest, ok := strings.CutPrefix(oracle, command+" ")
	if !ok || command == "" {
		return false
	}
	for _, w := range strings.Fields(rest) {
		if strings.HasPrefix(w, "-") || strings.ContainsAny(w, "/\\.=&|;<>$`(){}[]*?~\"'") {
			return false
		}
	}
	return true
}

// goalOf is the goal a user message's run works on, following continuations.
func (s *Session) goalOf(userID string) string {
	seen := map[string]bool{}
	for userID != "" && !seen[userID] {
		seen[userID] = true
		g := s.Goals[userID]
		if g == nil || g.Continues == "" {
			return userID
		}
		userID = g.Continues
	}
	return userID
}

// activeGoal is the goal of the open run, or "" before any user message.
func (s *Session) activeGoal() string {
	runs := sessionRuns(s)
	if len(runs) == 0 {
		return ""
	}
	return s.goalOf(s.Messages[runs[len(runs)-1].start].ID)
}

func (s *Session) messageIndex(id string) int {
	for i, m := range s.Messages {
		if m.ID == id {
			return i
		}
	}
	return -1
}

// lastWriteAfter is the index of the last successful write after index from,
// or -1.
func lastWriteAfter(s *Session, uses map[string]toolUse, from int) int {
	last := -1
	for i := max(from, 0); i < len(s.Messages); i++ {
		m := s.Messages[i]
		if m.Role == "tool" && !m.ToolFailed && isWriteTool(uses[m.ToolCallID].name) {
			last = i
		}
	}
	return last
}

// criterionStatus decides a criterion from the log alone.
func (s *Session) criterionStatus(c *Criterion, uses map[string]toolUse) critStatus {
	if c.Unverifiable != "" {
		return critStatus{state: critUnverifiable}
	}
	idx, id, state := -1, "", critOpen
	if c.Oracle != "" {
		oracle := normalizeCommand(c.Oracle)
		// Any run counts if no file changed after it: freshness, not the
		// recording time, is what makes evidence valid. A baseline taken
		// before the change goes stale at the change.
		for i := range s.Messages {
			m := s.Messages[i]
			if m.Role != "tool" || m.ToolFailed {
				continue
			}
			u := uses[m.ToolCallID]
			if u.name != toolExec || !oracleMatches(normalizeCommand(argString(u.args, "command")), oracle) {
				continue
			}
			idx, id = i, m.ID
			if execExitCode(m.Content) == 0 && (c.Expect == "" || outputHas(m.Content, c.Expect)) {
				state = critMet
			} else {
				state = critFailed
			}
		}
	} else if c.Check != nil {
		if idx = s.messageIndex(c.Check.ID); idx >= 0 {
			id, state = c.Check.ID, critMet
		}
	}
	if state == critMet && lastWriteAfter(s, uses, idx+1) > idx {
		state = critStale
	}
	return critStatus{state: state, evidence: id}
}

func (s *Session) messageText(id string) string {
	if i := s.messageIndex(id); i >= 0 {
		return s.Messages[i].Content
	}
	return ""
}

// ---------------------------------------------------------------------------
// The goal tool
// ---------------------------------------------------------------------------

const goalDescription = `Record and check the contract of the current request: when it counts as done and how that is proven.
  - criteria: before changing anything, record checkable criteria. Each has an oracle (the exact command whose output decides it), expect (text that output must contain), and when you observed the current state first, baseline (block id) and baseline_quote (text from that block). constraints: the user's own words that must hold.
  - check: for a criterion without an oracle, cite the evidence block and a quote from it.
  - unverifiable: a criterion you cannot check from your side, with the reason.
  - continue: this message refines an earlier goal (its user message id); its criteria apply.
Status is computed from tool output: running an oracle IS the check, you do not report it. expect is matched ignoring whitespace and case; baseline is optional.
When the project's tests prove the change, no criteria are needed: a bug fix whose failing test passes after the fix, or a change that adds tests and passes them. Record criteria for anything the tests do not show (a device, a page, a file the user will look at).`

// goalCriterionInput is one criterion as the agent sends it.
type goalCriterionInput struct {
	Text          string `json:"text"`
	Oracle        string `json:"oracle"`
	Expect        string `json:"expect"`
	Baseline      string `json:"baseline"`
	BaselineQuote string `json:"baseline_quote"`
	Source        string `json:"source"`
}

var lineGutter = regexp.MustCompile(`(?m)^\s*\d+\t`)

// GoalView is the active goal as an editor shows it.
type GoalView struct {
	Goal     string          `json:"goal"`
	Intent   string          `json:"intent"`
	Criteria []CriterionView `json:"criteria"`
	// Unchecked is set when files changed and no criteria were recorded.
	Unchecked bool `json:"unchecked,omitempty"`
}

// CriterionView is one criterion with its computed status.
type CriterionView struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	State    string `json:"state"`
	Evidence string `json:"evidence,omitempty"`
	Oracle   string `json:"oracle,omitempty"`
	Note     string `json:"note,omitempty"`
}

// ActiveGoalView reports the goal of the open run, or nil before any user
// message or when the goal has nothing recorded and nothing changed.
func (s *Session) ActiveGoalView() *GoalView {
	goal := s.activeGoal()
	if goal == "" {
		return nil
	}
	uses := toolUses(s)
	v := &GoalView{Goal: goal, Intent: truncateRunes(s.messageText(goal), 240)}
	if g := s.Goals[goal]; g != nil {
		for _, c := range g.Criteria {
			st := s.criterionStatus(c, uses)
			v.Criteria = append(v.Criteria, CriterionView{ID: c.ID, Text: c.Text, State: st.state, Evidence: st.evidence, Oracle: c.Oracle, Note: c.Unverifiable})
		}
	}
	if len(v.Criteria) == 0 {
		// The goal tool is no longer offered: the view is the verification
		// the loop computes (verify.go), shown as one criterion.
		ver := s.verification()
		if !ver.wrote {
			return nil
		}
		state := map[string]string{"verified": critMet, "failed": critFailed}[ver.state]
		if state == "" {
			state = critOpen
		}
		v.Criteria = append(v.Criteria, CriterionView{ID: "check", Text: "checked after the last change", State: state, Evidence: ver.evidence, Oracle: ver.command})
	}
	return v
}
