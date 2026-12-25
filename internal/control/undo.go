package control

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/undo"
)

// Turn is one finished piece of work, as Axon saw it from outside.
type Turn struct {
	Prompt, Reply string
	// Known says that a copy of the folder from before is there to compare
	// with. Then Files, DiffStat and DiffText are what this turn changed.
	Known              bool
	Files              []string
	DiffStat, DiffText string
	// Look says that the user only asked something: Reply is the answer.
	Look bool
	// Hurry is closed when the user says something new: looking longer at
	// this result would keep them waiting.
	Hurry <-chan struct{}
}

// UndoError is why work was not taken back, in words for the user. Nothing was
// touched.
type UndoError struct{ Text string }

func (e *UndoError) Error() string { return e.Text }

// BusyError is an UndoError that ends by itself: the agent is at other work.
type BusyError struct{ UndoError }

func (e *BusyError) Unwrap() error { return &e.UndoError }

// KeepCopies makes the manager keep a copy of the folder around each turn, so
// that its work can be shown and taken back. dir says where an agent works.
func (m *Manager) KeepCopies(s *undo.Store, dir func(AgentState) string) {
	m.mu.Lock()
	m.copies, m.workDir = s, dir
	m.mu.Unlock()
}

func (m *Manager) keeper(st AgentState) (*undo.Store, string) {
	m.mu.RLock()
	s, find := m.copies, m.workDir
	m.mu.RUnlock()
	dir := st.Cwd
	if find != nil {
		dir = find(st)
	}
	if s == nil || dir == "" {
		return nil, ""
	}
	return s, dir
}

// keepBefore copies the folder before a turn. After a turn that was cut short
// the older copy stays: what it left half done belongs to the next one.
func (m *Manager) keepBefore(w *managedWorker) {
	w.mu.Lock()
	st, ctx := w.state, w.ctx
	w.mu.Unlock()
	if st.Before != "" {
		return
	}
	s, dir := m.keeper(st)
	if s == nil {
		return
	}
	copied, err := s.Save(ctx, dir)
	if err != nil {
		// The work matters more; undo will say that there is no copy.
		fmt.Fprintf(os.Stderr, "axon: no copy of %s, so work there cannot be undone: %v\n", dir, err)
		return
	}
	w.mu.Lock()
	w.state.Before = copied
	w.mu.Unlock()
}

// seeChanges copies the folder after a turn and fills in what it changed.
func (m *Manager) seeChanges(ctx context.Context, st AgentState, t *Turn) (after string) {
	s, dir := m.keeper(st)
	if s == nil || st.Before == "" {
		return ""
	}
	after, err := s.Save(ctx, dir)
	if err != nil {
		return ""
	}
	if t.Files, err = s.Changed(ctx, dir, st.Before, after); err != nil {
		return ""
	}
	t.Known = len(t.Files) > 0 || len(s.Unseen(ctx, dir, st.Before, after)) == 0
	if len(t.Files) > 0 {
		t.DiffStat, t.DiffText, _ = s.Diff(ctx, dir, st.Before, after)
		if len(t.DiffText) > maxDiff {
			t.DiffText = strings.ToValidUTF8(t.DiffText[:maxDiff], "") + "\n…(diff truncated)"
		}
	}
	return after
}

// NothingChanged is what Checked says when an agent reports a change and no
// file is different.
const NothingChanged = "no file changed"

const maxDiff = 12000

// TellCutOff tells the user about the work a restart or a power cut ended, and
// the agent that did it. checked are the agents whose checked work ended, and
// what it was. Call it once, when everything else is set.
func (m *Manager) TellCutOff(checked map[string]string) {
	m.mu.RLock()
	var cut, asked, next []*managedWorker
	for _, w := range m.workers {
		w.mu.Lock()
		w.queue = slices.DeleteFunc(w.queue, func(q queuedPrompt) bool { return q.round }) // whoever sent it is gone
		if len(w.queue) > 0 && w.state.Unfinished == "" && checked[w.state.ID] == "" {
			next = append(next, w)
		}
		w.mu.Unlock()
		if w.state.Look && w.state.Unfinished != "" && checked[w.state.ID] == "" {
			asked = append(asked, w)
		} else if w.state.Unfinished != "" || checked[w.state.ID] != "" {
			cut = append(cut, w)
		}
	}
	m.mu.RUnlock()
	for _, w := range asked { // a question can simply be asked again
		w.mu.Lock()
		id, was := w.state.ID, w.state.Unfinished
		w.state.Unfinished = ""
		w.mu.Unlock()
		_, _ = m.send(context.Background(), id, SendRequest{Prompt: was, Look: true})
	}
	for _, w := range next { // not begun yet, so nothing is halfway
		if err := m.ensureHydrated(context.Background(), w); err == nil {
			w.signalWake()
		}
	}
	sort.Slice(cut, func(i, j int) bool { return cut[i].state.ID < cut[j].state.ID })
	// Asked once, about all of them: one yes has to be enough.
	var ids []string
	for _, w := range cut {
		if !w.state.Round || checked[w.state.ID] != "" {
			ids = append(ids, w.state.ID)
		}
	}
	told := 0
	for _, w := range cut {
		w.mu.Lock()
		after := ""
		was, step, goal := w.state.Unfinished, w.state.Round, checked[w.state.ID]
		if goal == "" {
			goal = w.state.LastUserInput
		} else {
			step = false
		}
		w.state.Unfinished = ""
		if was != "" {
			w.state.Note = "[Axon was restarted while you worked on what follows, so it is not finished. See what is there already before you go on with it.]\n" + was
			switch n := len(w.queue); n { // a no means these too, so they are named
			case 0:
			case 1:
				after = ". You also wanted: " + clipText(w.queue[0].task(), 60)
			default:
				after = fmt.Sprintf(". You also wanted: %s, and %d more", clipText(w.queue[0].task(), 60), n-1)
			}
			for _, q := range w.queue {
				w.state.Note += "\n\n[They said after that:]\n" + q.prompt
			}
			w.state.Note += "\n\n[The user now says:]\n"
			w.queue = nil // else what they say now would come last
		}
		w.mu.Unlock()
		if !step { // a step means nothing to the user
			told++
			question, with := "", []string(nil)
			if told == len(ids) {
				question, with = "Shall I go on?", ids[:told-1]
				if told > 1 {
					question = fmt.Sprintf("Shall I go on with all %d?", told)
				}
			}
			m.leftBehind(w, CardDone, func(files string) string {
				if files != "" {
					files = ", after " + files + " changed"
				}
				return fmt.Sprintf("I was cut off by a restart%s, while working on: %s%s", files, clipText(goal, 100), after)
			}, question, with...)
		}
	}
	if len(cut) > 0 {
		m.persist()
	}
}

// tellHalfway publishes what an agent left behind when the user stopped it.
func (m *Manager) tellHalfway(w *managedWorker) {
	m.leftBehind(w, CardDone, func(files string) string {
		if files == "" {
			return ""
		}
		return "I stopped halfway, and " + files + " already changed. Say undo to take that back."
	}, "")
}

// tellFailed publishes that an agent could not go on, and asks for the way on.
func (m *Manager) tellFailed(w *managedWorker, why error) {
	w.mu.Lock()
	question, st := "", w.state
	if len(w.queue) == 0 { // else it goes on by itself
		question = w.state.WayOn()
	}
	w.mu.Unlock()
	m.leftBehind(w, CardError, func(files string) string {
		if files != "" {
			files = " after " + files + " changed"
		}
		if waits := st.Waits(files); waits != "" {
			return waits
		}
		return fmt.Sprintf("It stopped%s: %s", files, clipText(why.Error(), 200))
	}, question)
}

// leftBehind publishes work that ended early, unless there is nothing to say.
func (m *Manager) leftBehind(w *managedWorker, kind CardKind, say func(files string) string, question string, with ...string) {
	w.mu.Lock()
	st := w.state
	w.state.Before = ""
	w.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var t Turn
	after := m.seeChanges(ctx, st, &t)
	files := ""
	switch n := len(t.Files); {
	case n == 1:
		files = "one file was"
	case n > 1:
		files = fmt.Sprintf("%d files were", n)
	}
	headline := say(files)
	if headline == "" {
		return
	}
	_, _ = m.PublishCard(ctx, WorkCard{
		AgentID: st.ID, Runner: st.Runner, Project: st.Project, Cwd: st.Cwd, Machine: st.Machine, Kind: kind,
		Headline: headline, Question: question, With: with,
		DiffStat: t.DiffStat, DiffText: t.DiffText, Before: st.Before, After: after,
	})
}

// undoCard takes back what a result changed and leaves everything else.
func (m *Manager) undoCard(ctx context.Context, card WorkCard, anyway bool, said time.Time) (WorkCard, error) {
	if card.Undone {
		return card, &UndoError{"That is undone already. Say \"bring it back\" to have it again."}
	}
	if card.Look {
		return card, &UndoError{"That was only an answer. It changed nothing."}
	}
	if card.Before == "" || card.After == "" {
		return card, &UndoError{"I have no copy from before that, so I can't take it back exactly. Tell me what it should be and I'll change it."}
	}
	if card.Before == card.After {
		return card, &UndoError{"That changed no files, so there is nothing to undo."}
	}
	begun, err := m.takeBackBegun(ctx, card)
	if err != nil {
		return card, err
	}
	files, was, left, err := m.turnBack(ctx, card, card.Before, card.After, anyway, said, "undo it")
	if err != nil {
		var no *UndoError
		if begun && errors.As(err, &no) {
			return card, &UndoError{"I stopped, and took back what I had begun. " + strings.Replace(no.Text, "Nothing is", "Nothing else is", 1)}
		}
		return card, err
	}
	if s, dir := m.keeper(AgentState{Cwd: card.Cwd, Project: card.Project}); s != nil {
		card.UndoneBut = strings.Join(s.Unseen(ctx, dir, card.Before, card.After), ", ")
	}
	if len(files) == 0 && card.UndoneBut != "" {
		return card, &UndoError{fmt.Sprintf("I couldn't look into %s then, so I have no copy to go back to. Tell me what it should be and I'll change it.", clipText(card.UndoneBut, 80))}
	}
	card.Undone, card.UndoneFiles, card.Was, card.Left = true, len(files), was, left
	m.noteFor(card.AgentID, fmt.Sprintf("[The user took back your result %q. Its files are again as they were before it. Do not bring it back unless asked.]\n\n", card.Headline))
	return card, nil
}

// letGo is how long an agent has to end its turn.
const letGo = 10 * time.Second

// takeBackBegun stops an agent that is changing the result further, as the
// user no longer wants the result at all, and takes back what it had begun.
// Work on anything else is left alone.
func (m *Manager) takeBackBegun(ctx context.Context, card WorkCard) (bool, error) {
	w, err := m.resolve(card.AgentID)
	if err != nil {
		return false, nil
	}
	checked := m.beingChecked(w)
	w.mu.Lock()
	working := w.state.Status == StatusWorking || w.state.Status == StatusInterrupting
	other := slices.ContainsFunc(w.queue, func(q queuedPrompt) bool { return q.on != card.ID && !(checked && q.round) })
	if checked {
		other = other || w.check != card.ID || w.from == ""
	} else {
		other = other || working && w.on != card.ID || !working && len(w.queue) == 0
	}
	if other || w.stopped {
		w.mu.Unlock()
		return false, nil
	}
	// Work that is done already cannot be stopped: it is a result of its own.
	done := working && w.state.CurrentStep == packing && !checked
	w.queue, w.back = nil, true
	if !done {
		w.state.Halted = true
	}
	stopped := !working
	if working && !done {
		w.state.Status = StatusInterrupting
		w.endTurn()
	}
	w.mu.Unlock()
	st := AgentState{ID: card.AgentID}
	for end := time.Now().Add(letGo); ; time.Sleep(10 * time.Millisecond) {
		if checked && m.beingChecked(w) {
			_ = m.Interrupt(ctx, st.ID) // a round may have begun just now
			if time.Now().Before(end) && ctx.Err() == nil {
				continue
			}
			working = true
			w.mu.Lock()
			w.back = false
			w.mu.Unlock()
			break
		}
		w.mu.Lock()
		st = w.state
		working = st.Status == StatusWorking || st.Status == StatusInterrupting
		if !working || time.Now().After(end) || ctx.Err() != nil {
			w.back = false
			w.mu.Unlock()
			break
		}
		w.mu.Unlock()
	}
	if working && done {
		return false, &UndoError{"It has just finished changing that further, and is still looking it over. Say \"undo it\" again in a moment."}
	}
	if working {
		return false, &UndoError{"I'm stopping it, but it hasn't let go yet. Say \"undo it\" again in a moment."}
	}
	s, dir := m.keeper(st)
	from := st.Before
	if checked {
		w.mu.Lock()
		since := w.since
		from = w.from
		w.mu.Unlock()
		if m.outcomeSince(st.ID, since) {
			w.mu.Lock()
			w.state.Halted = false
			w.mu.Unlock()
			return false, nil // it was done just before the stop: a result of its own
		}
	}
	if s == nil || from == "" { // it had not begun, or finished just now
		return stopped, nil
	}
	now, err := s.Save(ctx, dir)
	if err == nil && now != from {
		_, err = s.Undo(ctx, dir, from, now, false)
	}
	if err != nil {
		log.Printf("undo what was begun after %s: %v", card.ID, err)
		m.tellHalfway(w)
		return false, &UndoError{"I stopped it, but couldn't take back what it had begun. The disk may be full, or another program may be using the files."}
	}
	w.mu.Lock()
	w.state.Before = ""
	w.mu.Unlock()
	return true, nil
}

// goesOnFrom notes which result the user's words are about, before checked work
// goes on with them. Words about anything else make it more than that result.
func (m *Manager) goesOnFrom(ctx context.Context, agentID, cardID string) {
	w, err := m.resolve(agentID)
	if err != nil {
		return
	}
	m.mu.RLock()
	checked := m.cards[cardID].CycleID != ""
	m.mu.RUnlock()
	w.mu.Lock()
	st, same := w.state, w.check == cardID
	w.mu.Unlock()
	from := ""
	if m.beingChecked(w) {
		if same {
			return
		}
		cardID = ""
	} else if s, dir := m.keeper(st); s != nil && checked {
		from, _ = s.Save(ctx, dir)
	}
	w.mu.Lock()
	w.check, w.from, w.since = cardID, from, time.Now()
	w.mu.Unlock()
}

// outcomeSince is whether checked work of the agent has come to an end that the
// user was told of.
func (m *Manager) outcomeSince(agentID string, since time.Time) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.cards {
		if c.AgentID == agentID && c.CycleID != "" && c.CreatedAt.After(since) {
			return true
		}
	}
	return false
}

// beingChecked is whether the agent is in the middle of checked work. It may
// be idle then, while another looks at what it made.
func (m *Manager) beingChecked(w *managedWorker) bool {
	m.mu.RLock()
	working := m.working
	m.mu.RUnlock()
	w.mu.Lock()
	id := w.state.ID
	w.mu.Unlock()
	return working != nil && working(id)
}

// redoCard brings back what undoCard took, exactly as it was.
func (m *Manager) redoCard(ctx context.Context, card WorkCard, anyway bool, said time.Time) (WorkCard, error) {
	if !card.Undone {
		return card, &UndoError{"That is there already. It isn't undone."}
	}
	if card.Was == "" || card.Left == "" {
		card.Was, card.Left = card.After, card.Before
	}
	if _, _, _, err := m.turnBack(ctx, card, card.Was, card.Left, anyway, said, "bring it back"); err != nil {
		return card, err
	}
	card.Undone, card.UndoneFiles, card.Was, card.Left = false, 0, "", ""
	m.noteFor(card.AgentID, fmt.Sprintf("[The user took back your result %q and then brought it back. Its files are again as you left them.]\n\n", card.Headline))
	return card, nil
}

// noteFor is what an agent is told before the next words it gets.
func (m *Manager) noteFor(agentID, note string) {
	if w, err := m.resolve(agentID); err == nil {
		w.mu.Lock()
		w.state.Note = note
		w.mu.Unlock()
	}
}

// changedAfter is whether one of the files may have been changed after then. Of
// a file that is gone, its folder tells.
func changedAfter(dir string, files []string, then time.Time) bool {
	for _, f := range files {
		at := filepath.Join(dir, filepath.FromSlash(f))
		st, err := os.Lstat(at)
		if err != nil {
			st, err = os.Lstat(filepath.Dir(at))
		}
		if err != nil || st.ModTime().After(then) {
			return true
		}
	}
	return false
}

// turnBack makes what changed between two copies of a result's folder what it
// was in the first. was and left are the folder just before and after that, if
// they could be kept. say is what the user says to have it, and said when they
// said "anyway", if that was not now.
func (m *Manager) turnBack(ctx context.Context, card WorkCard, from, to string, anyway bool, said time.Time, say string) (files []string, was, left string, err error) {
	if w, err := m.resolve(card.AgentID); err == nil {
		checked := m.beingChecked(w)
		w.mu.Lock()
		busy := checked || w.state.Status == StatusWorking || w.state.Status == StatusInterrupting || len(w.queue) > 0
		w.mu.Unlock()
		if busy {
			return nil, "", "", &BusyError{UndoError{fmt.Sprintf("It is being worked on right now. Say \"stop\" first, then \"%s\".", say)}}
		}
	}
	s, dir := m.keeper(AgentState{Cwd: card.Cwd, Project: card.Project})
	if s == nil {
		return nil, "", "", &UndoError{"I can't undo on this machine."}
	}
	was, _ = s.Save(ctx, dir)
	files, err = s.Undo(ctx, dir, from, to, anyway && said.IsZero())
	var since *undo.ChangedSinceError
	if anyway && errors.As(err, &since) && !changedAfter(dir, since.Files, said) {
		files, err = s.Undo(ctx, dir, from, to, true)
	}
	var half *undo.HalfwayError
	switch {
	case errors.As(err, &since):
		return nil, "", "", &UndoError{fmt.Sprintf("Nothing is changed yet: %s. This would lose that. Say \"%s anyway\" if that's fine.", since, say)}
	case errors.As(err, &half):
		log.Printf("undo %s: %v", card.ID, err)
		return nil, "", "", &UndoError{fmt.Sprintf("That went wrong halfway, so some of these %d files may be mixed up. I still have both versions. Make room on the disk, close what uses the files, and say \"%s anyway\".", len(half.Files), say)}
	case err != nil:
		log.Printf("undo %s: %v", card.ID, err)
		return nil, "", "", &UndoError{"I couldn't do that, so I left your files as they are. The disk may be full, or another program may be using them."}
	}
	left, _ = s.Save(context.WithoutCancel(ctx), dir)
	return files, was, left, nil
}
