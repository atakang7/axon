package feedback

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/control"
)

// AwayError is what Work.Reply returns when the machine that made the result
// cannot be reached. Words are then kept until it can.
type AwayError struct {
	Machine string
	Err     error
}

func (e *AwayError) Error() string {
	return "I can't reach " + e.Machine + " right now. Nothing was changed."
}
func (e *AwayError) Unwrap() error { return e.Err }

// waiting is something the user said to a machine that was away.
type waiting struct {
	Card  control.WorkCard  `json:"card"`
	Reply control.CardReply `json:"reply"`
	At    time.Time         `json:"at"`
	// Busy means the machine is there, but the agent is at other work. It waits
	// for that alone and holds up nothing else.
	Busy bool `json:"busy,omitempty"`
}

// canWait is whether an answer still means the same later. Stopping is about
// this moment. An undo touches nothing that was changed since, and an "anyway"
// nothing that was changed after it was said.
func canWait(action string) bool { return !strings.EqualFold(action, "stop") }

// waitWith keeps a reply until its machine is back, or its agent free.
func (r *Router) waitWith(c control.WorkCard, reply control.CardReply, busy bool) error {
	now := time.Now()
	if plain, anyway := strings.CutSuffix(strings.ToLower(reply.Action), "_anyway"); anyway {
		reply.Said = now
		r.drop(func(w waiting) bool { // this one says it all
			return w.Card.ID == c.ID && strings.EqualFold(w.Card.Machine, c.Machine) && strings.EqualFold(w.Reply.Action, plain)
		})
	}
	return r.wait(waiting{Card: c, Reply: reply, At: now, Busy: busy})
}

// willBeUndone is whether the result is undone once its machine has heard what
// waits for it.
func (r *Router) willBeUndone(c control.WorkCard) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	undone := c.Undone
	for _, w := range r.waits {
		if w.Card.ID == c.ID && strings.EqualFold(w.Card.Machine, c.Machine) && turns(w.Reply.Action) {
			undone = strings.HasPrefix(strings.ToLower(w.Reply.Action), "undo")
		}
	}
	return undone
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
	if slices.ContainsFunc(r.waits, func(o waiting) bool { return w.Reply.Key != "" && o.Reply.Key == w.Reply.Key }) {
		return nil
	}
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
		if !w.Busy && (machine == "" || strings.EqualFold(w.Card.Machine, machine)) {
			return w, true
		}
	}
	return waiting{}, false
}

func (r *Router) drop(this func(waiting) bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := len(r.waits); n > 0 {
		if r.waits = slices.DeleteFunc(r.waits, this); len(r.waits) < n {
			_ = r.saveWaitingLocked()
		}
	}
}

// same is whether o is w, as it was given to wait.
func (w waiting) same(o waiting) bool { return w.Reply.Key == o.Reply.Key && w.At.Equal(o.At) }

// neverMind forgets an undo that waits for the agent to be free: the user has
// said something newer about that result.
func (r *Router) neverMind(c control.WorkCard) (dropped bool) {
	r.drop(func(w waiting) bool {
		it := w.Busy && w.Card.ID == c.ID && strings.EqualFold(w.Card.Machine, c.Machine)
		dropped = dropped || it
		return it
	})
	return dropped
}

// whenFree does the undos whose agents have finished what they were at, in the
// order they were said. In one folder none overtakes another.
func (r *Router) whenFree(ctx context.Context, machine string) {
	r.passing.Lock()
	defer r.passing.Unlock()
	r.mu.Lock()
	waits := slices.Clone(r.waits)
	r.mu.Unlock()
	still := map[string]bool{}
	for _, w := range waits {
		if !w.Busy || !strings.EqualFold(w.Card.Machine, machine) || still[w.Card.Cwd] {
			continue
		}
		got, err := r.work.Reply(ctx, w.Card.Machine, w.Card.ID, w.Reply)
		var away *AwayError
		var busy *control.BusyError
		if errors.As(err, &away) || err != nil && ctx.Err() != nil {
			return
		}
		if errors.As(err, &busy) {
			still[w.Card.Cwd] = true
			continue
		}
		r.drop(w.same)
		r.arrived(w, got, err, "The other work is done")
	}
}

// passOn gives a machine what was said to it while it was away, in the order it
// was said. Words that arrive are not announced: the result will be. An undo is,
// as nothing else tells of it, and so is what the maker does not take, because
// the user counts on it.
func (r *Router) passOn(ctx context.Context, machine string) {
	r.passing.Lock()
	defer r.passing.Unlock()
	for ctx.Err() == nil {
		w, ok := r.nextFor(machine)
		if !ok {
			return
		}
		got, err := r.work.Reply(ctx, w.Card.Machine, w.Card.ID, w.Reply)
		var away *AwayError
		if errors.As(err, &away) {
			return
		}
		if err != nil && ctx.Err() != nil {
			return
		}
		r.drop(w.same)
		var busy *control.BusyError
		if errors.As(err, &busy) {
			w.Busy = true
			if r.wait(w) == nil {
				continue
			}
		}
		r.arrived(w, got, err, w.Card.Machine+" is back")
	}
}

// arrived tells what became of words that had to wait.
func (r *Router) arrived(w waiting, got control.WorkCard, err error, now string) {
	var no *control.UndoError
	if errors.As(err, &no) {
		r.turnedLater(w.Card, now, no.Text)
	} else if err == nil && turns(w.Reply.Action) {
		got.Machine = cmp.Or(got.Machine, w.Card.Machine)
		r.turnedLater(got, now, r.turnedLine(w.Reply.Action, got))
	} else if err != nil {
		r.notTaken(w.Card.Machine, now, "what you said about "+nameOf(w.Card)+" didn't get through", w.Reply.Text)
	}
}

// turnedLater tells how an undo went that had to wait. What the user says next
// is about that result.
func (r *Router) turnedLater(c control.WorkCard, now, how string) {
	r.publish(News{Line: now + ". About " + nameOf(c) + ": " + how, At: time.Now(), Asked: true,
		Machine: c.Machine, CardID: c.ID, Project: c.Project, told: func() { r.show(c) }})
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
	if w.Waits {
		then = "I keep trying, it starts by itself once it can."
		if errors.Is(w.Err, control.ErrNoFolder) {
			then = "It starts by itself once the project is there."
		}
	}
	if w.Next.After(time.Now()) {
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
		r.whenFree(ctx, name)
	}
}
