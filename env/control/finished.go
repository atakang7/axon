package control

import (
	"context"
	"regexp"
	"strings"
	"time"
)

var (
	failedText  = regexp.MustCompile(`(?i)\b(FAIL|FAILED|build failed|compile error|panic:|exception)\b`)
	headerLine  = regexp.MustCompile(`^#{1,4}\s+(.+)$`)
	bulletLine  = regexp.MustCompile(`^(?:[-*•]|\d+\.)\s+(.+)$`)
	markdownOff = strings.NewReplacer("**", "", "__", "", "`", "")
)

// emptyHeaders are titles that say nothing about the work under them.
var emptyHeaders = map[string]bool{
	"summary": true, "what i built": true, "changes": true, "overview": true,
	"result": true, "done": true, "status": true,
}

// publishFinished publishes a card for a turn that ended with a reply, so the
// user hears about it, unless the agent published its own during the turn.
func (m *Manager) publishFinished(ctx context.Context, st AgentState, prompt, reply string, since time.Time) {
	if m.publishedSince(st, since) {
		return
	}
	headline, question := digest(st.Name, prompt, reply)
	card := WorkCard{
		AgentID: st.ID, Runner: st.Runner, Project: st.Project, Cwd: m.workDir(st), Machine: st.Machine,
		Kind: CardDone, Headline: headline, Summary: clipText(reply, 420), Question: question,
	}
	if question != "" {
		card.Kind = CardDecision
	}
	if failedText.MatchString(reply) {
		card.VerifyStatus = "fail"
	}
	_, _ = m.PublishCard(ctx, card)
}

func (m *Manager) publishedSince(st AgentState, since time.Time) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.cards {
		mine := strings.EqualFold(c.AgentID, st.ID) || (st.Name != "" && strings.EqualFold(c.AgentID, st.Name))
		if mine && !c.CreatedAt.Before(since) {
			return true
		}
	}
	return false
}

// workDir is the folder an agent works in, also when it was started by project
// name only.
func (m *Manager) workDir(st AgentState) string {
	m.mu.RLock()
	find := m.projectDir
	m.mu.RUnlock()
	if st.Cwd != "" || st.Project == "" || find == nil {
		return st.Cwd
	}
	return find(st.Project)
}

// digest picks the line of a reply that says what was done, and the question it
// asks, if any.
func digest(name, prompt, reply string) (headline, question string) {
	for _, line := range strings.Split(reply, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "```") {
			continue
		}
		if h := headerLine.FindStringSubmatch(line); h != nil {
			title := plainText(h[1])
			if headline == "" && !emptyHeaders[strings.ToLower(strings.Trim(title, ": "))] {
				headline = title
			}
			continue
		}
		if bulletLine.MatchString(line) {
			continue
		}
		asks := strings.HasSuffix(line, "?")
		if asks && len(line) <= 180 {
			question = plainText(line)
		}
		if headline == "" && !asks {
			headline = clipText(plainText(line), 90)
		}
	}
	if headline == "" {
		if name == "" {
			name = "Task"
		}
		if headline = name + " — step complete"; strings.TrimSpace(prompt) != "" {
			headline = name + " — " + clipText(prompt, 72)
		}
	}
	if len(headline) > 95 {
		headline = clipText(headline, 92)
	}
	return headline, question
}

func plainText(s string) string { return strings.TrimSpace(markdownOff.Replace(s)) }
