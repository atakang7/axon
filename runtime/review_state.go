package axon

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/atakang7/axon/v2/runtime/playbook"
)

// reviewLog reads the reviewers' side of a run out of the session's log:
// what changed, who saw it and what they said. It only reads.
type reviewLog struct{ *Session }

func reviewsOf(s *Session) reviewLog { return reviewLog{s} }

func (a crew) reviews() reviewLog { return reviewsOf(a.session) }

// reviewState is what the reviewers said about the open run's last visual
// change.
type reviewState struct {
	changed   bool   // the run wrote something people see
	freshShot string // newest screenshot path taken after the last visual write
	judged    bool   // judges saw screenshots after the last such write
	judgePass bool   // and no judge said FAIL
	judgeSaid string
	tasted    bool // the brother saw screenshots after the last such write
	tasteYes  bool // and said this is what the user wants
	tasteSaid string
}

var (
	judgeFail  = regexp.MustCompile(`\bFAIL(ED|S)?\b`)
	judgePassW = regexp.MustCompile(`(?i)\bpass(ed|es)?\b`)
	notYet     = regexp.MustCompile(`(?i)\bNOT YET\b|\bnot what I want\b`)
	tasteGood  = regexp.MustCompile(`\bYES\b|(?i:\bthis is what I want\b)|\bAPPROVED\b`)
)

func (s reviewLog) reviewState() reviewState {
	var st reviewState
	runs := sessionRuns(s.Session)
	if len(runs) == 0 {
		return st
	}
	r := runs[len(runs)-1]
	uses := toolUses(s.Session)
	last := -1
	for i := r.start + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role == "tool" && !m.ToolFailed && isWriteTool(u.name) {
			for _, p := range writtenPaths(json.RawMessage(u.raw)) {
				if isVisualPath(p) {
					last = i
				}
			}
		}
	}
	if last < 0 {
		return st
	}
	st.changed = true
	for i := last + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		if isShotTool(u.name) {
			for _, p := range shotPath.FindAllString(m.Content, -1) {
				p = strings.ReplaceAll(p, `\\`, `\`)
				if fileExists(p) {
					st.freshShot = p
					break
				}
			}
		}
		if councilUnanswered(m) || !showedImage(m, u) {
			continue
		}
		switch {
		case isBrotherTool(u.name):
			st.tasted = true
			st.tasteSaid = m.Content
			st.tasteYes = tasteGood.MatchString(m.Content) && !notYet.MatchString(m.Content)
		case isCouncilTool(u.name):
			st.judged = true
			st.judgeSaid = m.Content
			st.judgePass = !judgeFail.MatchString(noFail.ReplaceAllString(m.Content, "")) && judgePassW.MatchString(m.Content)
		}
	}
	return st
}

// done reports whether the run's visual result passed both reviews.
func (st reviewState) done(hasBrother bool) bool {
	if !st.changed {
		return true
	}
	return st.judged && st.judgePass && (!hasBrother || (st.tasted && st.tasteYes))
}

// nextReviewNote is the runtime note for what is still missing.
func (st reviewState) nextReviewNote(contract string, hasBrother bool) string {
	var b strings.Builder
	needsFix := (st.judged && !st.judgePass) || (hasBrother && st.tasted && !st.tasteYes)
	if st.freshShot != "" && !needsFix {
		b.WriteString(playbook.ShotWaitingNote + st.freshShot + ".")
		if !st.judged {
			b.WriteString(playbook.CallCouncil + fmt.Sprintf("%q", st.freshShot) + playbook.CallCouncilAsk)
		}
		if hasBrother && !st.tasted {
			b.WriteString(playbook.CallBrother + fmt.Sprintf("%q", st.freshShot) + playbook.CallBrotherAsk)
		}
		if contract != "" {
			b.WriteString(" Attach " + contract + " too.")
		}
		b.WriteString("]")
		return b.String()
	}
	b.WriteString(playbook.NotDoneNote)
	switch {
	case !st.judged:
		b.WriteString(playbook.SendToCouncil)
	case !st.judgePass:
		b.WriteString(playbook.JudgesRejected + oneLine(st.judgeSaid, 1200) + playbook.ThenCouncil)
	}
	if hasBrother {
		switch {
		case !st.tasted:
			b.WriteString(playbook.SendToBrother)
		case !st.tasteYes:
			b.WriteString(playbook.BrotherRejected + oneLine(st.tasteSaid, 1200) + playbook.ThenBrother)
		}
	}
	if contract != "" {
		b.WriteString(" Attach " + contract + " to both.")
	}
	b.WriteString(playbook.OnlyWhatIsSeen)
	return b.String()
}

// reviewOutcome labels a turn that ran out of review rounds.
func (st reviewState) reviewOutcome() string {
	if !st.judged || !st.judgePass {
		return playbook.JudgesBlocked + fmt.Sprint(playbook.ReviewRounds) + " rounds"
	}
	return playbook.TasteNotes
}

var shotPath = regexp.MustCompile(`(?i)(?:[A-Z]:[\\/]|/)[^\s"'<>|*?]+\.(?:png|jpe?g|webp)`)

// latestShots finds the newest screenshot paths the run produced or sent.
func (s reviewLog) latestShots(n int) []string {
	runs := sessionRuns(s.Session)
	if len(runs) == 0 {
		return nil
	}
	r := runs[len(runs)-1]
	var out []string
	for i := len(s.Messages) - 1; i > r.start && len(out) < n; i-- {
		m := s.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		for _, p := range shotPath.FindAllString(m.Content, -1) {
			p = strings.ReplaceAll(p, `\\`, `\`)
			if len(out) < n && fileExists(p) && !hasString(out, p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func hasString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// runWrites lists the paths the open run wrote, in order, and how many
// successful write calls it made.
func (s reviewLog) runWrites() ([]string, int) {
	runs := sessionRuns(s.Session)
	if len(runs) == 0 {
		return nil, 0
	}
	r := runs[len(runs)-1]
	uses := toolUses(s.Session)
	var paths []string
	n := 0
	for i := r.start + 1; i < len(s.Messages); i++ {
		m := s.Messages[i]
		u := uses[m.ToolCallID]
		if m.Role == "tool" && !m.ToolFailed && isWriteTool(u.name) {
			n++
			for _, p := range writtenPaths(json.RawMessage(u.raw)) {
				if !hasString(paths, p) {
					paths = append(paths, p)
				}
			}
		}
	}
	return paths, n
}

// writesSinceBrother returns how many successful file writes happened after
// the last answered brother call in the open run (or a large number if none).
func (s reviewLog) writesSinceBrother() int {
	runs := sessionRuns(s.Session)
	if len(runs) == 0 {
		return 1 << 20
	}
	uses := toolUses(s.Session)
	writes := 0
	for i := len(s.Messages) - 1; i > runs[len(runs)-1].start; i-- {
		m := s.Messages[i]
		if m.Role != "tool" || m.ToolFailed {
			continue
		}
		u := uses[m.ToolCallID]
		if isBrotherTool(u.name) && !councilUnanswered(m) {
			return writes
		}
		if isWriteTool(u.name) {
			writes++
		}
	}
	return 1 << 20
}
