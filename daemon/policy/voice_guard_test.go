package policy

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/daemon/hub"
)

func TestVoiceOnlyReadsAndSendsAndPCHelperDoor(t *testing.T) {
	voice := VoiceManifest()
	phone := hub.Manifest{Kind: hub.KindApp, Name: "mobile", Can: []string{"read", "send", "approve", "settings"}}

	// 1. Voice is allowed to read and send, and refused for exec, approve, settings.
	for _, okAct := range []string{"read", "send"} {
		if err := CheckAppAction(voice, okAct); err != nil {
			t.Errorf("voice %q should be allowed: %v", okAct, err)
		}
	}
	for _, badAct := range []string{"exec", "approve", "settings"} {
		if err := CheckAppAction(voice, badAct); !errors.Is(err, ErrDenied) {
			t.Errorf("voice %q = %v, want ErrDenied", badAct, err)
		}
	}

	// 2. pc-helper on desktop (outside: ask) opens only with trusted approval, for one job.
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	now := time.Now().UTC()
	desktop := hub.Manifest{Kind: hub.KindMachine, Name: "desktop", Rules: map[string]string{"outside": "ask"}}
	eng := &Engine{
		Machine:     desktop,
		MachinePub:  pub,
		MachinePriv: priv,
		Now:         func() time.Time { return now },
		AskUser: func(_ context.Context, _ home.Permission) (hub.Manifest, Answer, error) {
			return phone, AnswerOnce, nil
		},
	}
	ok, pass, err := eng.Evaluate(context.Background(), PCHelperManifest(), Request{
		Machine:    "desktop",
		JobID:      "job-open-app",
		Actor:      "pc-helper",
		Capability: "outside",
		Action:     "open music player",
	})
	if !ok || err != nil || pass == nil {
		t.Fatalf("pc-helper on desktop: ok=%v pass=%v err=%v", ok, pass, err)
	}

	// 3. The Hub machine's outside door NEVER opens, even for pc-helper.
	hubEng := &Engine{
		Machine: HubMachineManifest("hub-box"),
		AskUser: func(_ context.Context, _ home.Permission) (hub.Manifest, Answer, error) {
			t.Error("Hub machine should never ask; outside is never")
			return phone, AnswerOnce, nil
		},
	}
	if ok, _, err := hubEng.Evaluate(context.Background(), PCHelperManifest(), Request{
		Machine:    "hub-box",
		JobID:      "job-hub",
		Actor:      "pc-helper",
		Capability: "outside",
		Action:     "open shell",
	}); ok || !errors.Is(err, ErrDenied) {
		t.Fatalf("pc-helper on Hub: ok=%v err=%v, want ErrDenied", ok, err)
	}
}

func TestDesktopAppManifest(t *testing.T) {
	m := AppManifest("desktop")
	if m.Kind != hub.KindApp || m.Name != "desktop" {
		t.Fatalf("AppManifest(desktop) = %+v", m)
	}
	for _, act := range []string{"read", "send", "approve", "settings"} {
		if err := CheckAppAction(m, act); err != nil {
			t.Errorf("desktop %q should be allowed: %v", act, err)
		}
	}
	if err := CheckAppAction(m, "exec"); !errors.Is(err, ErrDenied) {
		t.Errorf("desktop exec = %v, want ErrDenied", err)
	}
}
