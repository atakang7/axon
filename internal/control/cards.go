package control

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/atakang7/axon/v2/internal/letters"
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
	CardRound    CardStatus = "round" // a step of checked work: for the checker, not for the user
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
// Board, VS Code, phone).
type WorkCard struct {
	nth uint64 // counts up as they are published: a clock can stand still or go back

	ID           string     `json:"id"`
	AgentID      string     `json:"agent_id,omitempty"`
	Name         string     `json:"name,omitempty"` // what the agent was called, for when it is gone
	Runner       string     `json:"runner,omitempty"`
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
	VerifyStatus string     `json:"verify_status,omitempty"` // what Axon saw itself: "pass", "fail", or "unverified"
	Checked      string     `json:"checked,omitempty"`       // what was looked at, in a few words
	Before       string     `json:"before,omitempty"`        // copies of the folder around the work,
	After        string     `json:"after,omitempty"`         // for taking it back
	Undone       bool       `json:"undone,omitempty"`
	UndoneFiles  int        `json:"undone_files,omitempty"`
	UndoneBut    string     `json:"undone_but,omitempty"` // what may have changed too, but could not be read
	Was          string     `json:"was,omitempty"`        // copies of the folder around taking it
	Left         string     `json:"left,omitempty"`       // back, for bringing it back
	Artifacts    []Artifact `json:"artifacts,omitempty"`
	Question     string     `json:"question,omitempty"`
	With         []string   `json:"with,omitempty"` // other agents a plain yes to the question is meant for
	Status       CardStatus `json:"status"`
	Reply        string     `json:"reply,omitempty"`
	Heard        string     `json:"heard,omitempty"` // the key of the last reply that came with one
	Look         bool       `json:"look,omitempty"`  // the answer to a question, in Summary: nothing was changed
	CycleID      string     `json:"cycle_id,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	ResolvedAt   *time.Time `json:"resolved_at,omitempty"`
}

// Of says whether the user can mean this result by whoever made it or what it
// is about.
func (c WorkCard) Of(said string) bool {
	return c.AgentID == said || SameName(c.Name, said) || About(said, c.Project, c.Cwd)
}

// CardReply is a human response to a WorkCard from any surface (Voice or UI).
type CardReply struct {
	Text   string   `json:"text,omitempty"`
	Action string   `json:"action,omitempty"` // "approve", "revise", "stop", "undo", "undo_anyway", "redo", "redo_anyway", or ""
	Mode   SendMode `json:"mode,omitempty"`   // defaults to ModeSteer
	Wrong  bool     `json:"wrong,omitempty"`  // the result is not what it was said to be
	Key    string   `json:"key,omitempty"`    // see NewKey: the same words said again count once
	// Said is when the user said an "anyway" that had to wait. It covers what
	// was changed by then, and nothing newer.
	Said time.Time `json:"said,omitzero"`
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
		return WorkCard{}, ErrNoHeadline
	}
	now := time.Now()
	card.nth = m.seq.Add(1)
	if card.ID == "" {
		card.ID = fmt.Sprintf("card-%d", card.nth)
	}
	if card.Kind == "" {
		card.Kind = CardDone
	}
	if card.Machine == "" {
		card.Machine = m.machine
	}
	card.Status = CardOpen
	if w, err := m.resolve(card.AgentID); err == nil && card.AgentID != "" {
		w.mu.Lock()
		card.Name = cmp.Or(card.Name, w.state.Name)
		// Interrupting, too: something new was said just as the step ended.
		if s := w.state.Status; card.CycleID == "" && w.state.Round && (s == StatusWorking || s == StatusInterrupting) {
			card.Status = CardRound
		}
		w.mu.Unlock()
	}

	m.mu.Lock()
	// Always later than the one before, by the clock on the wall: whoever
	// listens takes an earlier one for old, also when the clock was set back.
	card.CreatedAt = now
	for _, c := range m.cards {
		if at := c.CreatedAt.Round(0); !card.CreatedAt.Round(0).After(at) {
			card.CreatedAt = at.Add(time.Microsecond)
		}
	}
	if m.cards == nil {
		m.cards = map[string]WorkCard{}
	}
	m.cards[card.ID] = card
	m.dropOldCardsLocked()
	m.mu.Unlock()
	if card.VerifyStatus == "pass" || card.VerifyStatus == "fail" {
		m.record.judge(card.AgentID, now, card.VerifyStatus == "pass")
	}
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

// maxCards is how many results are kept: all of them are saved on every change.
const maxCards = 500

// dropOldCardsLocked forgets the oldest results past maxCards, answered ones
// first. The focused one stays.
func (m *Manager) dropOldCardsLocked() {
	if len(m.cards) <= maxCards {
		return
	}
	old := make([]WorkCard, 0, len(m.cards))
	for _, c := range m.cards {
		if c.ID != m.focusedCardID {
			old = append(old, c)
		}
	}
	sort.Slice(old, func(i, j int) bool {
		if a, b := old[i].Status == CardOpen, old[j].Status == CardOpen; a != b {
			return b
		}
		return old[i].CreatedAt.Before(old[j].CreatedAt)
	})
	for _, c := range old[:len(m.cards)-maxCards] {
		delete(m.cards, c.ID)
	}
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

// ReplyCard hands the user's words to whoever made the result, then resolves
// the card. A reply that could not be delivered leaves the card as it was. A
// card can be answered again: the words still go to its maker.
func (m *Manager) ReplyCard(ctx context.Context, cardID string, reply CardReply) (WorkCard, error) {
	m.mu.RLock()
	card, ok := m.cards[cardID]
	m.mu.RUnlock()
	if !ok {
		return WorkCard{}, fmt.Errorf("%w: %q", ErrCardNotFound, cardID)
	}
	if reply.Key != "" && card.Heard == reply.Key {
		return card, nil
	}
	text := strings.TrimSpace(reply.Text)
	if text == "" {
		text = strings.TrimSpace(reply.Action)
	}
	maker := card.AgentID
	var turned *WorkCard // taken back, or brought back
	var err error
	switch action := strings.ToLower(strings.TrimSpace(reply.Action)); action {
	case "undo", "undo_anyway":
		back, err := m.undoCard(ctx, card, action == "undo_anyway", reply.Said)
		if err != nil {
			return WorkCard{}, err
		}
		turned, text = &back, "undo"
	case "redo", "redo_anyway":
		again, err := m.redoCard(ctx, card, action == "redo_anyway", reply.Said)
		if err != nil {
			return WorkCard{}, err
		}
		turned, text = &again, "bring it back"
	default:
		if maker, err = m.deliver(ctx, card, reply); err != nil {
			return WorkCard{}, fmt.Errorf("control: the reply did not reach the agent: %w", err)
		}
		if PlainYes(text) {
			for _, id := range card.With {
				if err := m.answer(ctx, id, "", SendRequest{Prompt: text, Mode: ModeQueue}); err != nil && !errors.Is(err, ErrNotFound) {
					return WorkCard{}, fmt.Errorf("control: the reply did not reach every agent: %w", err)
				}
			}
		}
	}

	switch {
	case turned != nil:
		m.record.judge(card.AgentID, card.CreatedAt, !turned.Undone)
	case reply.Wrong:
		m.record.judge(card.AgentID, card.CreatedAt, false)
	case strings.EqualFold(strings.TrimSpace(reply.Action), "approve"):
		m.record.judge(card.AgentID, card.CreatedAt, true)
	}

	now := time.Now()
	m.mu.Lock()
	card = m.cards[cardID]
	card.AgentID, card.With = maker, nil // a second yes is not for everyone again
	if turned != nil {
		card.Undone, card.UndoneFiles, card.UndoneBut, card.Was, card.Left = turned.Undone, turned.UndoneFiles, turned.UndoneBut, turned.Was, turned.Left
	}
	card.Status = CardResolved
	card.ResolvedAt = &now
	card.Reply = text
	if reply.Key != "" {
		card.Heard = reply.Key
	}
	m.cards[cardID] = card
	m.mu.Unlock()
	m.persist()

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

// answer gives an agent the user's answer. Work that was to be checked is still
// to be checked. No words are a plain yes.
func (m *Manager) answer(ctx context.Context, agentID, words string, req SendRequest) error {
	m.goesOnFrom(ctx, agentID, req.on)
	m.mu.RLock()
	goOn := m.goOn
	m.mu.RUnlock()
	if words == "" {
		if w, err := m.resolve(agentID); err == nil {
			if err := m.useOther(ctx, w); err != nil {
				return err
			}
		}
	}
	if goOn != nil {
		if took, err := goOn(ctx, agentID, words); took || err != nil {
			return err
		}
	}
	_, err := m.send(ctx, agentID, req)
	return err
}

// PlainYes is whether the words only agree. Anything with more in them is
// about the one thing that was asked last.
func PlainYes(s string) bool {
	s = strings.ReplaceAll(letters.Lower(s), "keep going", "go on") // but "keep it" leaves it as it is
	words := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) })
	for _, w := range words {
		if !yesWords[w] {
			return false
		}
	}
	return len(words) > 0
}

var yesWords = map[string]bool{
	"yes": true, "yeah": true, "yep": true, "sure": true, "ok": true, "okay": true, "please": true, "approve": true,
	"go": true, "on": true, "ahead": true, "continue": true, "carry": true, "do": true, "with": true,
	"try": true, "again": true, "retry": true,
	"it": true, "them": true, "all": true, "both": true, "of": true,
	"evet": true, "tamam": true, "olur": true, "devam": true, "et": true, "hepsi": true, "hepsine": true, "lütfen": true,
	"tekrar": true, "dene": true,
}

// deliver passes a reply on and returns the agent that has it now: the card's
// own, or a new one in the same folder when that one is gone.
func (m *Manager) deliver(ctx context.Context, card WorkCard, reply CardReply) (string, error) {
	action := strings.ToLower(strings.TrimSpace(reply.Action))
	text := strings.TrimSpace(reply.Text)
	if card.AgentID == "" {
		return "", nil // a script's card: it reads the answer from the card
	}
	if card.Kind == CardError && plainNo(text) && action == "" {
		m.leaveIt(card.AgentID)
		return card.AgentID, nil
	}
	if action == "stop" {
		if err := m.Stop(ctx, card.AgentID); err != nil && !errors.Is(err, ErrNotFound) {
			return "", err
		}
		return card.AgentID, nil
	}
	approved := action == "approve" && (text == "" || strings.EqualFold(text, "approve"))
	if approved {
		text = "Approved — proceed."
	} else if text == "" {
		text = strings.TrimSpace(reply.Action)
	}
	if text == "" {
		return card.AgentID, nil
	}
	req := SendRequest{
		Prompt: fmt.Sprintf("[User feedback on your result %q]: %s", card.Headline, text),
		Mode:   reply.Mode,
		on:     card.ID,
	}
	if m.heard(card.AgentID, reply.Key) {
		return card.AgentID, nil
	}
	var err error
	// To approve what is still wrong is to take it as it is.
	if approved && card.VerifyStatus == "fail" {
		_, err = m.send(ctx, card.AgentID, req)
	} else {
		words := text
		if approved || PlainYes(text) {
			words = ""
		}
		err = m.answer(ctx, card.AgentID, words, req)
	}
	gone := errors.Is(err, ErrNotFound) || errors.Is(err, ErrAlreadyEnded)
	if !gone || approved {
		if gone {
			err = nil // finished and approved: nothing is left to do
		}
		return card.AgentID, err
	}
	if m.factory == nil || card.Cwd == "" {
		return "", err
	}
	next, err := m.Spawn(ctx, SpawnSpec{
		Name:          cmp.Or(card.Name, card.Project),
		Runner:        card.Runner,
		Project:       card.Project,
		Cwd:           card.Cwd,
		InitialPrompt: takeover(card, text),
		Key:           reply.Key,
	})
	return next.ID, err
}

// takeover tells a new agent what the one before it made and what is wanted now.
func takeover(card WorkCard, text string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "An earlier agent worked in this folder and is gone. You take over.\nIts last result: %s\n", card.Headline)
	if card.Summary != "" {
		fmt.Fprintf(&b, "%s\n", card.Summary)
	}
	if card.DiffStat != "" {
		fmt.Fprintf(&b, "Files it changed:\n%s\n", card.DiffStat)
	}
	fmt.Fprintf(&b, "\nThe user looked at that result and says: %s", text)
	return b.String()
}
