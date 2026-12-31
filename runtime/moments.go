package axon

import (
	"fmt"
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

	// Before-call moments (evaluated right before asking the model).
	MomentVisualFilesReadBeforeWrite Moment = "visual files read before write"
	MomentFilesReadBeforeWrite       Moment = "files read before write"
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

// sayFor returns what the agent's nudges say at moment, joined with "\n", or
// "" when none match. Each rule speaks at most Max times per request (or its
// moment's default limit).
func (a *Agent) sayFor(moment Moment, vars map[string]string) string {
	if a == nil || len(a.nudges) == 0 || moment == "" {
		return ""
	}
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
	text := a.sayFor(moment, vars)
	if text == "" {
		return ""
	}
	if !strings.HasPrefix(text, "\n") {
		return "\n" + text
	}
	return text
}

func fmtInt(n int) string { return fmt.Sprint(n) }
