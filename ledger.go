package axon

import (
	"fmt"
	"regexp"
	"time"

	"github.com/atakang7/axon/v2/internal/session"
)

// runSpend is the spend at the start of the user's request, so brother sees
// what this job alone has cost.
type runSpend struct {
	at       time.Time
	tokens   int
	cost     float64
	requests int
}

func (a *Agent) markRunStart() {
	a.usageMu.Lock()
	defer a.usageMu.Unlock()
	a.run = runSpend{at: time.Now(), tokens: a.session.PromptTokens + a.session.CompletionTokens, cost: a.session.Cost, requests: a.session.Requests}
}

// runLedger is what this job has spent so far. Brother owns the quality
// direction, and it can only steer what it can see: time, tokens, money,
// iterations, and what was built and checked.
func (a *Agent) runLedger() string {
	if a.session == nil || a.run.at.IsZero() {
		return ""
	}
	a.usageMu.Lock()
	tokens := a.session.PromptTokens + a.session.CompletionTokens - a.run.tokens
	cost := a.session.Cost - a.run.cost
	iters := a.session.Requests - a.run.requests
	a.usageMu.Unlock()
	writes := a.judgeCount(session.IsWriteTool)
	delegates := a.judgeCount(func(n string) bool { return n == session.ToolDelegate })
	councils := a.judgeCount(isCouncilTool)
	brothers := a.judgeCount(isBrotherTool)
	return fmt.Sprintf("[run ledger] %s elapsed, %d model steps, %dk tokens, $%.2f; %d file writes, %d delegate_file, %d council and %d brother answers (budget %d). You own the quality direction for this job; the executor is a small model that follows you. Name exactly what to build or fix next and what to delegate to you. When quality per minute has flattened against the ideal, say STOP and what to ship.\n\n",
		time.Since(a.run.at).Round(time.Second), iters, tokens/1000, cost, writes, delegates, councils, brothers, a.brotherBudget())
}

// brotherStopRe is brother's final call: a YES that also says STOP ("YES.
// STOP — ship it"). A NOT YET that ends "then STOP and ship" is still a fix.
var brotherStopRe = regexp.MustCompile(`(?is)\bYES\b[^a-z]{0,6}STOP\b`)

const brotherStopNote = "brother, who owns the quality direction, said YES and STOP: the job is done. Make no more edits, screenshots or reviews (a later council FAIL does not reopen it). Write your final report now."
