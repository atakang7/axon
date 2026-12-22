package feedback

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/control"
)

// AwayError is what Work.Reply returns when the machine that made the result
// cannot be reached. Words are then kept until it can.
type AwayError struct {
	Machine string
	// Unsure means the words may have arrived all the same.
	Unsure bool
	Err    error
}

func (e *AwayError) Error() string {
	return "I can't reach " + e.Machine + " right now. Nothing was changed."
}
func (e *AwayError) Unwrap() error { return e.Err }

// waiting is something the user said to a machine that was away.
type waiting struct {
	Card   control.WorkCard  `json:"card"`
	Reply  control.CardReply `json:"reply"`
	Unsure bool              `json:"unsure,omitempty"`
	At     time.Time         `json:"at"`
}

// canWait is whether an answer still means the same later. Taking something
// back or stopping it is about this moment.
func canWait(action string) bool {
	switch strings.ToLower(action) {
	case "stop", "undo", "undo_anyway":
		return false
	}
	return true
}

func (r *Router) loadWaiting() {
	if b, err := os.ReadFile(r.waitingFile); err == nil {
		_ = json.Unmarshal(b, &r.waits)
	}
}

func (r *Router) saveWaitingLocked() error {
	if r.waitingFile == "" {
		return nil
	}
	b, err := json.Marshal(r.waits)
	if err != nil {
		return err
	}
	return atomicfile.Save(r.waitingFile, b)
}

// wait keeps the words. An error means they are not safe, and the user has to
// hear that.
func (r *Router) wait(w waiting) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.waits = append(r.waits, w)
	if err := r.saveWaitingLocked(); err != nil {
		r.waits = r.waits[:len(r.waits)-1]
		return err
	}
	return nil
}

// nextFor is the oldest thing waiting for a machine, or for any with "".
func (r *Router) nextFor(machine string) (waiting, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, w := range r.waits {
		if machine == "" || strings.EqualFold(w.Card.Machine, machine) {
			return w, true
		}
	}
	return waiting{}, false
}

func (r *Router) dropFirst(machine string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, w := range r.waits {
		if strings.EqualFold(w.Card.Machine, machine) {
			r.waits = append(r.waits[:i:i], r.waits[i+1:]...)
			_ = r.saveWaitingLocked()
			return
		}
	}
}

func (r *Router) unsure(machine string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.waits {
		if strings.EqualFold(r.waits[i].Card.Machine, machine) {
			r.waits[i].Unsure = true
			_ = r.saveWaitingLocked()
			return
		}
	}
}

// passOn gives a machine what was said to it while it was away, in the order it
// was said. What arrives is not announced: the result will be. What the maker
// does not take is, because the user counts on it.
func (r *Router) passOn(ctx context.Context, machine string) {
	r.passing.Lock()
	defer r.passing.Unlock()
	for ctx.Err() == nil {
		w, ok := r.nextFor(machine)
		if !ok {
			return
		}
		if w.Unsure && r.arrived(ctx, w) {
			r.dropFirst(machine)
			continue
		}
		_, err := r.work.Reply(ctx, w.Card.Machine, w.Card.ID, w.Reply)
		var away *AwayError
		if errors.As(err, &away) {
			if away.Unsure {
				r.unsure(machine)
			}
			return
		}
		if err != nil && ctx.Err() != nil {
			return
		}
		r.dropFirst(machine)
		if err != nil {
			r.notTaken(w.Card.Machine, w.Card.Machine+" is back", "what you said about "+nameOf(w.Card)+" didn't get through", w.Reply.Text)
		}
	}
}

// notTaken says that a machine refused what waited until now.
func (r *Router) notTaken(machine, now, what, said string) {
	r.notDone(machine, now+", but "+what, said, "Say it again as something new.")
}

// notStarted is work that waited and could not start: which, why, and what
// happens next.
func (r *Router) notStarted(now string, w control.NotTaken) {
	what := now + ", but the work on " + cmp.Or(w.Name, "it") + " couldn't start"
	if w.Err != nil {
		why := strings.TrimPrefix(strings.TrimPrefix(w.Err.Error(), "control: "), "spawn failed: ")
		what += " (" + firstLine(why, 120) + ")"
	}
	then := "Say it again as something new."
	if !w.Next.IsZero() {
		then = "It tries again " + w.Next.Local().Format("Monday at 15:04") + "."
	}
	r.notDone(w.Machine, what, w.Prompt, then)
}

func firstLine(s string, most int) string {
	first := []rune(strings.TrimSpace(strings.SplitN(strings.TrimSpace(s), "\n", 2)[0]))
	if len(first) > most {
		first = append(first[:most], '…')
	}
	return string(first)
}

func (r *Router) notDone(machine, line, said, then string) {
	if first := firstLine(said, 80); first != "" {
		line += ": \"" + first + "\""
	}
	r.publish(News{Line: line + ". " + then, At: time.Now(), Asked: true, Machine: machine})
}

// passOnAll tries every machine something waits for.
func (r *Router) passOnAll(ctx context.Context) {
	r.mu.Lock()
	names := map[string]bool{}
	for _, w := range r.waits {
		names[strings.ToLower(w.Card.Machine)] = true
	}
	r.mu.Unlock()
	for name := range names {
		r.passOn(ctx, name)
	}
}

// arrived is whether words nobody confirmed did reach their result.
func (r *Router) arrived(ctx context.Context, w waiting) bool {
	for _, c := range r.work.Cards(ctx) {
		if c.ID == w.Card.ID && strings.EqualFold(c.Machine, w.Card.Machine) {
			return c.Status == control.CardResolved && c.Reply == w.Reply.Text
		}
	}
	return false
}
