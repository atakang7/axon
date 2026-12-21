package control

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

var ErrCardNotFound = errors.New("control: work card not found")

// CardKind classifies why an agent emitted a WorkCard.
type CardKind string

const (
	CardReview   CardKind = "review"
	CardDecision CardKind = "decision"
	CardDone     CardKind = "done"
	CardError    CardKind = "error"
)

// CardStatus tracks whether a WorkCard is still awaiting human action.
type CardStatus string

const (
	CardOpen     CardStatus = "open"
	CardResolved CardStatus = "resolved"
)

// Artifact is one visual or inspectable attachment on a WorkCard.
type Artifact struct {
	Type    string `json:"type"`              // "image", "url", "diff", "file"
	Path    string `json:"path,omitempty"`    // local file path (for image/diff/file)
	Href    string `json:"href,omitempty"`    // clickable URL (for url)
	Caption string `json:"caption,omitempty"` // short human label
}

// WorkCard is the standardized output contract every Axon agent uses to report
// milestones, screenshots, previews, or decisions to ANY surface (Voice, Web
// Board, VS Code, mobile, Telegram/Discord).
type WorkCard struct {
	ID           string     `json:"id"`
	AgentID      string     `json:"agent_id,omitempty"`
	Runner       string     `json:"runner,omitempty"` // "axon", "claude", "codex", "antigravity"
	Project      string     `json:"project,omitempty"`
	Cwd          string     `json:"cwd,omitempty"`
	Branch       string     `json:"branch,omitempty"`
	Machine      string     `json:"machine,omitempty"`
	Kind         CardKind   `json:"kind"`
	Headline     string     `json:"headline"`
	Summary      string     `json:"summary,omitempty"`
	CoreBullets  []string   `json:"core_bullets,omitempty"`
	LiveURL      string     `json:"live_url,omitempty"`
	DiffStat     string     `json:"diff_stat,omitempty"`
	DiffText     string     `json:"diff_text,omitempty"`
	VerifyStatus string     `json:"verify_status,omitempty"` // "pass", "fail", "unverified"
	Artifacts    []Artifact `json:"artifacts,omitempty"`
	Question     string     `json:"question,omitempty"`
	Status       CardStatus `json:"status"`
	Reply        string     `json:"reply,omitempty"`
	CycleID      string     `json:"cycle_id,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	ResolvedAt   *time.Time `json:"resolved_at,omitempty"`
}

// CardReply is a human response to a WorkCard from any surface (Voice or UI).
type CardReply struct {
	Text   string   `json:"text,omitempty"`
	Action string   `json:"action,omitempty"` // "approve", "revise", "stop", or ""
	Mode   SendMode `json:"mode,omitempty"`   // defaults to ModeSteer
}

// Additional FleetEvent kinds for WorkCards.
const (
	EventCardPublished EventKind = "card_published"
	EventCardResolved  EventKind = "card_resolved"
)

// PublishCard stores a WorkCard and broadcasts EventCardPublished over SSE so
// every attached surface (Voice, /board, VS Code) sees it immediately.
func (m *Manager) PublishCard(_ context.Context, card WorkCard) (WorkCard, error) {
	if strings.TrimSpace(card.Headline) == "" {
		return WorkCard{}, errors.New("control: card headline required")
	}
	now := time.Now()
	n := m.seq.Add(1)
	if card.ID == "" {
		card.ID = fmt.Sprintf("card-%d", n)
	}
	if card.Kind == "" {
		card.Kind = CardDone
	}
	if card.Machine == "" {
		card.Machine = m.machine
	}
	card.Status = CardOpen
	card.CreatedAt = now

	m.mu.Lock()
	if m.cards == nil {
		m.cards = map[string]WorkCard{}
	}
	m.cards[card.ID] = card
	m.mu.Unlock()
	m.persist()

	m.emit(FleetEvent{
		Kind:    EventCardPublished,
		AgentID: card.AgentID,
		Machine: card.Machine,
		Summary: card.Headline,
		Detail:  card.ID,
		At:      now,
	})
	return card, nil
}

// ListCards returns WorkCards newest-first (optionally filtered to open only).
func (m *Manager) ListCards(_ context.Context, openOnly bool) ([]WorkCard, error) {
	m.mu.RLock()
	out := make([]WorkCard, 0, len(m.cards))
	for _, c := range m.cards {
		if openOnly && c.Status != CardOpen {
			continue
		}
		out = append(out, c)
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// ReplyCard resolves a WorkCard and forwards the human's decision directly to
// the owning agent via Send or Stop.
func (m *Manager) ReplyCard(ctx context.Context, cardID string, reply CardReply) (WorkCard, error) {
	m.mu.Lock()
	card, ok := m.cards[cardID]
	if !ok {
		m.mu.Unlock()
		return WorkCard{}, fmt.Errorf("%w: %q", ErrCardNotFound, cardID)
	}
	now := time.Now()
	card.Status = CardResolved
	card.ResolvedAt = &now
	text := strings.TrimSpace(reply.Text)
	if text == "" && reply.Action != "" {
		text = reply.Action
	}
	card.Reply = text
	m.cards[cardID] = card
	m.mu.Unlock()
	m.persist()

	if card.AgentID != "" {
		switch strings.ToLower(strings.TrimSpace(reply.Action)) {
		case "stop":
			_ = m.Stop(ctx, card.AgentID)
		default:
			msg := text
			if strings.EqualFold(reply.Action, "approve") && msg == "approve" {
				msg = "Approved — proceed."
			}
			if msg != "" {
				mode := reply.Mode
				if mode == "" {
					mode = ModeSteer
				}
				contextual := fmt.Sprintf("[User feedback on WorkCard %s (%q)]: %s", card.ID, card.Headline, msg)
				_, _ = m.Send(ctx, card.AgentID, SendRequest{Prompt: contextual, Mode: mode})
			}
		}
	}

	m.emit(FleetEvent{
		Kind:    EventCardResolved,
		AgentID: card.AgentID,
		Machine: card.Machine,
		Summary: text,
		Detail:  card.ID,
		At:      now,
	})
	return card, nil
}
