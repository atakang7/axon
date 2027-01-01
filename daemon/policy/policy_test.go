package policy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/daemon/hub"
)

func TestPolicyFreeAskNeverPassesDelegationAndRuleOfTwo(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	machine := hub.Manifest{
		Kind: hub.KindMachine,
		Name: "work-pc",
		Rules: map[string]string{
			"internet": "free",
			"devices":  "ask",
			"outside":  "never",
		},
	}
	coder := hub.Manifest{Kind: hub.KindAgent, Name: "coder"}
	phone := hub.Manifest{Kind: hub.KindApp, Name: "phone", Can: []string{"read", "send", "approve"}}
	voice := hub.Manifest{Kind: hub.KindApp, Name: "voice", Can: []string{"read", "send"}}

	var decisions []DecisionRecord
	var lastQ home.Permission
	eng := &Engine{
		Machine:     machine,
		MachinePub:  pub,
		MachinePriv: priv,
		Now:         func() time.Time { return now },
		OnDecision:  func(r DecisionRecord) { decisions = append(decisions, r) },
		AskUser: func(_ context.Context, q home.Permission) (hub.Manifest, Answer, error) {
			lastQ = q
			return phone, AnswerOnce, nil
		},
	}
	ctx := context.Background()

	// 1. Free rule (internet) -> allowed without asking.
	if ok, _, err := eng.Evaluate(ctx, coder, Request{Machine: "work-pc", JobID: "j1", Actor: "coder", Capability: "internet"}); !ok || err != nil {
		t.Fatalf("free internet: ok=%v err=%v", ok, err)
	}

	// 2. Never rule (outside) -> denied without asking.
	if ok, _, err := eng.Evaluate(ctx, coder, Request{Machine: "work-pc", JobID: "j1", Actor: "coder", Capability: "outside"}); ok || !errors.Is(err, ErrDenied) {
		t.Fatalf("never outside: ok=%v err=%v", ok, err)
	}

	// 3. Unmentioned capability -> defaults to ask, returns a 10-minute pass.
	ok, pass, err := eng.Evaluate(ctx, coder, Request{Machine: "work-pc", JobID: "j1", Actor: "coder", Capability: "clipboard", Action: "read clipboard"})
	if !ok || err != nil || pass == nil {
		t.Fatalf("unknown capability ask: ok=%v pass=%v err=%v", ok, pass, err)
	}

	// 4. Pass fails after 10 minutes, on another machine, and for another job.
	if err := VerifyPass(pub, *pass, "coder", "j1", "work-pc", "clipboard", now.Add(5*time.Minute)); err != nil {
		t.Fatalf("valid pass failed: %v", err)
	}
	if err := VerifyPass(pub, *pass, "coder", "j1", "work-pc", "clipboard", now.Add(11*time.Minute)); !errors.Is(err, ErrExpiredPass) {
		t.Fatalf("expired pass = %v, want ErrExpiredPass", err)
	}
	if err := VerifyPass(pub, *pass, "coder", "j1", "other-pc", "clipboard", now.Add(1*time.Minute)); !errors.Is(err, ErrPassScope) {
		t.Fatalf("wrong machine pass = %v, want ErrPassScope", err)
	}
	if err := VerifyPass(pub, *pass, "coder", "j2", "work-pc", "clipboard", now.Add(1*time.Minute)); !errors.Is(err, ErrPassScope) {
		t.Fatalf("wrong job pass = %v, want ErrPassScope", err)
	}

	// 5. Delegation chain: helper -> coder always asks and names both!
	lastQ = home.Permission{}
	ok, _, err = eng.Evaluate(ctx, coder, Request{
		Machine:    "work-pc",
		JobID:      "j1",
		Actor:      "coder",
		Chain:      []string{"helper", "coder"},
		Capability: "internet",
		Action:     "fetch URL",
	})
	if !ok || err != nil || !strings.Contains(lastQ.Who, "helper -> coder") {
		t.Fatalf("delegation question = %+v, ok=%v err=%v", lastQ, ok, err)
	}

	// 6. Rule of Two escalates even a "free" capability to Ask.
	rule, _ := eng.EffectiveRule(coder, Request{
		Machine:        "work-pc",
		Capability:     "internet",
		UntrustedInput: true,
		PrivateData:    true,
		ExternalEffect: true,
	})
	if rule != Ask {
		t.Fatalf("Rule of Two = %s, want ask", rule)
	}

	// 7. Voice or an agent CANNOT approve a question.
	eng.AskUser = func(_ context.Context, _ home.Permission) (hub.Manifest, Answer, error) {
		return voice, AnswerOnce, nil
	}
	if ok, _, err := eng.Evaluate(ctx, coder, Request{Machine: "work-pc", JobID: "j1", Actor: "coder", Capability: "devices"}); ok || !errors.Is(err, ErrCannotApprove) {
		t.Fatalf("voice approving: ok=%v err=%v, want ErrCannotApprove", ok, err)
	}
	eng.AskUser = func(_ context.Context, _ home.Permission) (hub.Manifest, Answer, error) {
		return coder, AnswerOnce, nil
	}
	if ok, _, err := eng.Evaluate(ctx, coder, Request{Machine: "work-pc", JobID: "j1", Actor: "coder", Capability: "devices"}); ok || !errors.Is(err, ErrCannotApprove) {
		t.Fatalf("agent self-approving: ok=%v err=%v, want ErrCannotApprove", ok, err)
	}

	if len(decisions) == 0 {
		t.Fatal("expected trace DecisionRecords to be recorded")
	}
}
