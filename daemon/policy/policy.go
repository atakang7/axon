// Package policy implements Axon's three-word permission engine (free, ask,
// never), short-lived signed passes, and Meta's Rule of Two escalation.
package policy

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/daemon/hub"
)

// Rule is one of the three answers a machine can give.
type Rule string

const (
	Free  Rule = "free"
	Ask   Rule = "ask"
	Never Rule = "never"
)

// Answer is a human's response to an Ask question.
type Answer string

const (
	AnswerOnce   Answer = "once"
	AnswerAlways Answer = "always"
	AnswerNo     Answer = "no"
)

var (
	ErrDenied        = errors.New("policy: action denied")
	ErrCannotApprove = errors.New("policy: caller is not allowed to approve permission questions")
)

// Request describes one action being evaluated on the target machine.
type Request struct {
	Machine    string   // target machine being used
	JobID      string   // current job / trace id
	Actor      string   // agent or app requesting the action
	Chain      []string // delegation chain (e.g. ["helper", "coder"])
	Capability string   // e.g. "internet", "devices", "outside", "chrome"
	Action     string   // plain-words description of what is requested
	Always     string   // what a yes for good is written down for; Capability when empty

	// Rule of Two signals: if all three are true, the machine MUST ask.
	UntrustedInput bool
	PrivateData    bool
	ExternalEffect bool

	// Optional short-lived pass granting a one-time "yes" for this exact job/machine/capability.
	Pass *Pass
}

// Question is the plain-words prompt delivered to an approving window (or local machine).
type Question struct {
	Who        string `json:"who"`
	What       string `json:"what"`
	Where      string `json:"where"`
	Capability string `json:"capability"`
	JobID      string `json:"job_id"`
	Always     string `json:"always,omitempty"`
}

// DecisionRecord is emitted for every permission decision so it lands in the trace.
type DecisionRecord struct {
	At         time.Time `json:"at"`
	Machine    string    `json:"machine"`
	JobID      string    `json:"job_id"`
	Who        string    `json:"who"`
	Capability string    `json:"capability"`
	Rule       Rule      `json:"rule"`
	Allowed    bool      `json:"allowed"`
	Reason     string    `json:"reason"`
}

// Approver delivers a Question to a human-trusted window and returns the
// approver's manifest + Answer. A timeout or error counts as AnswerNo.
type Approver func(ctx context.Context, q Question) (approver hub.Manifest, ans Answer, err error)

// Engine evaluates requests on the target machine using that machine's signed
// manifest, the actor's signed manifest, and optional short-lived passes.
type Engine struct {
	Machine     hub.Manifest
	MachinePub  ed25519.PublicKey // verifies passes issued by this machine
	MachinePriv ed25519.PrivateKey
	AskUser     Approver
	OnDecision  func(DecisionRecord)
	Now         func() time.Time
}

func (e *Engine) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now().UTC()
}

// EffectiveRule computes the static rule for req before asking the user.
// Anything not explicitly written counts as Ask; Never always wins; Rule of Two
// escalates Free to Ask; a valid Pass satisfies Ask for that exact job/machine.
func (e *Engine) EffectiveRule(actor hub.Manifest, req Request) (Rule, string) {
	capName := strings.ToLower(strings.TrimSpace(req.Capability))

	// Machine has the last word.
	mRule := parseRule(e.Machine.Rules[capName])
	if own, ok := e.Machine.Rules[RuleKey(capName, req.Actor)]; ok && mRule != Never {
		mRule = parseRule(own)
	}
	if mRule == Never {
		return Never, "machine forbids " + capName
	}

	// Actor's own manifest may also forbid it.
	if actor.Rules != nil {
		if aRule := parseRule(actor.Rules[capName]); aRule == Never {
			return Never, "actor manifest forbids " + capName
		}
	}

	// Rule of Two: untrusted input + private data + external effect ALWAYS asks.
	if req.UntrustedInput && req.PrivateData && req.ExternalEffect {
		return Ask, "rule of two: untrusted input + private data + external effect"
	}

	// Delegation from a weaker helper to a stronger agent always asks.
	if len(req.Chain) > 1 {
		return Ask, "delegated request from " + strings.Join(req.Chain, " -> ")
	}

	// If machine allows free, actor must also allow it (or not restrict it to ask).
	if mRule == Free {
		if actor.Rules != nil {
			if raw, ok := actor.Rules[capName]; ok && parseRule(raw) == Ask {
				return Ask, "actor manifest requires ask for " + capName
			}
		}
		return Free, "machine allows " + capName
	}

	return Ask, "default ask for " + capName
}

// Evaluate decides whether req is allowed, asking a trusted approver when the
// rule is Ask and recording the decision for the trace.
func (e *Engine) Evaluate(ctx context.Context, actor hub.Manifest, req Request) (allowed bool, issuedPass *Pass, err error) {
	who := req.Actor
	if len(req.Chain) > 0 {
		who = strings.Join(req.Chain, " -> ")
	}
	rule, reason := e.EffectiveRule(actor, req)

	record := func(ok bool, rsn string) {
		if e.OnDecision != nil {
			e.OnDecision(DecisionRecord{
				At:         e.now(),
				Machine:    req.Machine,
				JobID:      req.JobID,
				Who:        who,
				Capability: req.Capability,
				Rule:       rule,
				Allowed:    ok,
				Reason:     rsn,
			})
		}
	}

	switch rule {
	case Free:
		record(true, reason)
		return true, nil, nil
	case Never:
		record(false, reason)
		return false, nil, fmt.Errorf("%w: %s", ErrDenied, reason)
	}

	// Check if caller holds a valid, non-delegated pass for this exact job/machine/capability.
	if req.Pass != nil && len(req.Chain) <= 1 {
		if err := VerifyPass(e.MachinePub, *req.Pass, req.Actor, req.JobID, req.Machine, req.Capability, e.now()); err == nil {
			record(true, "approved by active pass")
			return true, req.Pass, nil
		}
	}

	if e.AskUser == nil {
		record(false, "no approver available")
		return false, nil, fmt.Errorf("%w: no approver available", ErrDenied)
	}

	q := Question{
		Who:        who,
		What:       req.Action,
		Where:      req.Machine,
		Capability: req.Capability,
		JobID:      req.JobID,
		Always:     req.Always,
	}
	approver, ans, askErr := e.AskUser(ctx, q)
	if askErr != nil || ans == "" || ans == AnswerNo {
		record(false, "no or no answer")
		return false, nil, fmt.Errorf("%w: you said no, or did not answer in time", ErrDenied)
	}
	// An agent can NEVER answer its own question or another agent's question.
	if approver.Kind == hub.KindAgent || !approver.HasCapability("approve") {
		record(false, "approver lacks approve capability")
		return false, nil, ErrCannotApprove
	}

	var p *Pass
	if ans == AnswerOnce && len(e.MachinePriv) == ed25519.PrivateKeySize {
		signed, serr := IssuePass(e.MachinePriv, req.Actor, req.JobID, req.Machine, req.Capability, e.now().Add(DefaultPassTTL))
		if serr == nil {
			p = &signed
		}
	}
	record(true, "approved ("+string(ans)+") by "+approver.Name)
	return true, p, nil
}

// RuleKey is the name a rule is written under: for everyone, or for one caller,
// which then wins over the one for everyone unless that says never.
func RuleKey(capability, who string) string {
	key := strings.ToLower(strings.TrimSpace(capability))
	if who = strings.ToLower(strings.TrimSpace(who)); who != "" {
		key += " for " + who
	}
	return key
}

func parseRule(s string) Rule {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "free":
		return Free
	case "never":
		return Never
	default:
		return Ask
	}
}
