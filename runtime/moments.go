package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Moment names a well-known point in the agent loop. Both nudges (piece 04)
// and moment-triggered tools (piece 05) share this single list of plain names.
type Moment string

const (
	// Tool-result moments (evaluated after a tool call finishes).
	MomentEditFailedTwice               Moment = "edit failed twice"
	MomentEditFailedTwiceWithBrother    Moment = "edit failed twice with brother"
	MomentCleanScreenshot               Moment = "clean screenshot"
	MomentCleanScreenshotWithReview     Moment = "clean screenshot with review"
	MomentScreenshotsBrokenTwice        Moment = "screenshots broken twice"
	MomentScreenshotBroken              Moment = "screenshot broken"
	MomentScreenshotBrokenWithReview    Moment = "screenshot broken with review"
	MomentEditsFailedCheckTwice         Moment = "edits failed check twice"
	MomentCommandsFailedThree           Moment = "commands failed three times"
	MomentShellProbingWithCouncil       Moment = "shell probing with council"
	MomentShellProbingWithBrother       Moment = "shell probing with brother"
	MomentShellProbing                  Moment = "shell probing"
	MomentShellUsedForReading           Moment = "shell used for reading"
	MomentShellUsedForReadingWithReview Moment = "shell used for reading with review"
	MomentCouncilReviewedTwice          Moment = "council reviewed twice"
	MomentBrotherSaidStop               Moment = "brother said stop"
	MomentReviewRejected                Moment = "review rejected"
	MomentAfterFileWrite                Moment = "after file write"
	MomentAfterToolCall                 Moment = "after tool call"
	MomentAfterToolBatch                Moment = "after tool batch"

	// Before-call moments (evaluated right before asking the model).
	MomentVisualFilesReadBeforeWrite Moment = "visual files read before write"
	MomentFilesReadBeforeWrite       Moment = "files read before write"
	MomentBeforeModelCall            Moment = "before model call"
	MomentBudgetLow                  Moment = "budget low"
	MomentStepLimitReached           Moment = "step limit reached"

	// Turn-end and lifecycle moments.
	MomentCopiedRuntimeNote         Moment = "copied runtime note"
	MomentTextToolCall              Moment = "text tool call"
	MomentDanglingColon             Moment = "dangling colon"
	MomentAboutToFinishFailingCheck Moment = "about to finish with failing check"
	MomentAboutToFinishUnchecked    Moment = "about to finish unchecked"
	MomentAboutToFinish             Moment = "about to finish"
	MomentTurnStarted               Moment = "turn started"

	// Moments only the runtime's own tools listen to. A hook may stop the
	// request at the first two by returning an error.
	momentRequestArrived Moment = "request arrived"
	momentTurnEnding     Moment = "turn ending"
	momentTurnEnded      Moment = "turn ended"
)

var knownMoments = map[Moment]bool{
	MomentEditFailedTwice:               true,
	MomentEditFailedTwiceWithBrother:    true,
	MomentCleanScreenshot:               true,
	MomentCleanScreenshotWithReview:     true,
	MomentScreenshotsBrokenTwice:        true,
	MomentScreenshotBroken:              true,
	MomentScreenshotBrokenWithReview:    true,
	MomentEditsFailedCheckTwice:         true,
	MomentCommandsFailedThree:           true,
	MomentShellProbingWithCouncil:       true,
	MomentShellProbingWithBrother:       true,
	MomentShellProbing:                  true,
	MomentShellUsedForReading:           true,
	MomentShellUsedForReadingWithReview: true,
	MomentCouncilReviewedTwice:          true,
	MomentBrotherSaidStop:               true,
	MomentReviewRejected:                true,
	MomentAfterFileWrite:                true,
	MomentVisualFilesReadBeforeWrite:    true,
	MomentFilesReadBeforeWrite:          true,
	MomentBudgetLow:                     true,
	MomentStepLimitReached:              true,
	MomentCopiedRuntimeNote:             true,
	MomentTextToolCall:                  true,
	MomentDanglingColon:                 true,
	MomentAboutToFinishFailingCheck:     true,
	MomentAboutToFinishUnchecked:        true,
	MomentAboutToFinish:                 true,
	MomentTurnStarted:                   true,
	MomentBeforeModelCall:               true,
	MomentAfterToolCall:                 true,
	MomentAfterToolBatch:                true,
}

// MomentEvent is what a tool listening to a moment is told about it.
type MomentEvent struct {
	Moment Moment
	Input  string          // the user's request, at "turn started"
	Args   json.RawMessage // the call's arguments, at "after file write"
	calls  int             // tool calls made, once the turn ended
}

// MomentOutcome is what a tool wants to happen at a moment. The zero value
// changes nothing.
type MomentOutcome struct {
	Input   string   // replaces the user's request, at "turn started"
	Note    string   // told to the model; at "about to finish" the turn goes on
	Why     []string // told to the user
	Outcome string   // added to the answer, at "about to finish"
	Again   bool     // the turn goes on: the tool added to the conversation itself
}

// hook is a listener on moments.
type hook struct {
	name string
	when []Moment
	on   func(ctx context.Context, ev MomentEvent) (MomentOutcome, error)
}

// runHooks tells the hooks listening at ev.Moment and merges what they want.
// At "about to finish" the first one that keeps the turn going is enough. An
// error stops the request where the runtime allows it (momentRequestArrived,
// momentTurnEnding) and is shown to the user everywhere else.
func (a *Agent) runHooks(ctx context.Context, ev MomentEvent) (MomentOutcome, error) {
	var out MomentOutcome
	for _, h := range a.hooks {
		if !slices.Contains(h.when, ev.Moment) {
			continue
		}
		got, err := h.on(ctx, ev)
		if err != nil {
			if ev.Moment == momentRequestArrived || ev.Moment == momentTurnEnding {
				return MomentOutcome{}, err
			}
			out.Why = append(out.Why, h.name+": "+err.Error())
			continue
		}
		if got.Input != "" {
			out.Input, ev.Input = got.Input, got.Input
		}
		out.Note = joinNotes(out.Note, got.Note)
		out.Outcome = joinNotes(out.Outcome, got.Outcome)
		out.Why = append(out.Why, got.Why...)
		out.Again = out.Again || got.Again
		if ev.Moment == MomentAboutToFinish && (got.Note != "" || got.Again) {
			break
		}
	}
	return out, nil
}

// fire is a moment of the loop itself: hooks first, then nudges.
func (a *Agent) fire(ctx context.Context, ev MomentEvent) (MomentOutcome, error) {
	out, err := a.runHooks(ctx, ev)
	if err != nil {
		return out, err
	}
	finishing := ev.Moment == MomentAboutToFinish
	if finishing && (out.Note != "" || out.Again) {
		return out, nil
	}
	if note := a.nudgesAt(ev.Moment, nil); note != "" {
		out.Note = joinNotes(out.Note, note)
		if finishing {
			out.Why = append(out.Why, "about to finish nudge fired")
		}
	}
	return out, nil
}

// IsKnownMoment reports whether name is in the runtime's list of moments.
func IsKnownMoment(name string) bool {
	return knownMoments[Moment(strings.TrimSpace(name))]
}

// Nudge is a declarative "when this happens, say that" rule from axon.yaml.
type Nudge struct {
	When Moment
	Say  string
	Max  int // optional per-turn cap; 0 uses the moment's default repeat cap
	Line int // YAML line number when loaded from a manifest
}

// defaultMomentMax returns the default per-turn repeat cap for turn-level
// moments (0 means unbounded per turn, matching per-result nudges).
func defaultMomentMax(m Moment) int {
	switch m {
	case MomentCopiedRuntimeNote, MomentDanglingColon,
		MomentAboutToFinishFailingCheck, MomentAboutToFinishUnchecked, MomentAboutToFinish:
		return 1
	case MomentTextToolCall:
		return 2
	default:
		return 0
	}
}

func renderNudgeTemplate(say string, vars map[string]string) string {
	if len(vars) == 0 || !strings.Contains(say, "{") {
		return say
	}
	out := say
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{"+k+"}", v)
	}
	return out
}

// sayFor returns what nudges and listening tools say at moment, joined with
// "\n", or "" when nobody speaks.
func (a *Agent) sayFor(moment Moment, vars map[string]string) string {
	return a.sayAt(MomentEvent{Moment: moment}, vars)
}

func (a *Agent) sayAt(ev MomentEvent, vars map[string]string) string {
	if a == nil || ev.Moment == "" {
		return ""
	}
	text := a.nudgesAt(ev.Moment, vars)
	ctx := a.callCtx
	if ctx == nil {
		ctx = context.Background()
	}
	out, _ := a.runHooks(ctx, ev)
	for _, s := range []string{out.Note, out.Outcome} {
		if text != "" && s != "" {
			text += "\n"
		}
		text += s
	}
	return text
}

// silent reports that nobody listens to any moment.
func (a *Agent) silent() bool { return len(a.nudges) == 0 && len(a.hooks) == 0 }

// nudgesAt returns what the agent's nudges say at moment, joined with "\n".
// Each rule speaks at most Max times per request (or its moment's default
// limit).
func (a *Agent) nudgesAt(moment Moment, vars map[string]string) string {
	if len(a.nudges) == 0 {
		return ""
	}
	a.nudgeMu.Lock() // read-only tools finish concurrently
	defer a.nudgeMu.Unlock()
	if a.nudgeHits == nil {
		a.nudgeHits = map[int]int{}
	}
	var parts []string
	for i, n := range a.nudges {
		if n.When != moment || n.Say == "" {
			continue
		}
		limit := n.Max
		if limit == 0 {
			limit = defaultMomentMax(moment)
		}
		if limit > 0 && a.nudgeHits[i] >= limit {
			continue
		}
		a.nudgeHits[i]++
		parts = append(parts, renderNudgeTemplate(n.Say, vars))
	}
	return strings.Join(parts, "\n")
}

// sayForResult returns the rendered nudge text formatted for appending to a
// tool result (with a leading newline), or "" when no nudge matches.
func (a *Agent) sayForResult(moment Moment, vars map[string]string) string {
	return onNewLine(a.sayFor(moment, vars))
}

func onNewLine(text string) string {
	if text == "" {
		return ""
	}
	if !strings.HasPrefix(text, "\n") {
		return "\n" + text
	}
	return text
}

func fmtInt(n int) string { return fmt.Sprint(n) }
