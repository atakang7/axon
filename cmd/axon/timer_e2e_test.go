package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/feedback"
)

// A timer set from the phone rings on the phone, even when the daemon died
// while it ran, and only once.
func TestATimerFromThePhoneRingsAfterACrash(t *testing.T) {
	e := newCLIEnv(t)
	e.llm.reply = func(_ int, body map[string]any) []string {
		msgs, _ := body["messages"].([]any)
		if last, _ := msgs[len(msgs)-1].(map[string]any); last["role"] == "tool" {
			if out, _ := last["content"].(string); !strings.Contains(out, "fires_at") {
				return []string{textChunk("It failed: " + out), usageChunk(5, 5)}
			}
			return []string{textChunk("[softly] I'll tell you."), usageChunk(5, 5)}
		}
		return []string{toolChunk("t1", "fleet_agents", `{"action":"remind","seconds":3,"name":"pasta"}`), usageChunk(5, 5)}
	}
	tg := newChat(t)
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	e.writeFile(t, filepath.Join(e.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_TELEGRAM_URL", tg.URL)
	t.Setenv("AXON_OPENROUTER_URL", e.llm.srv.URL)
	d := startAxonEnv(t, e.work)

	tg.say("tell me when the pasta is ready", 0)
	if l := tg.reads(t, "I'll tell you."); strings.Contains(l.Text, "[") {
		t.Errorf("the phone shows how to say it: %q", l.Text)
	}
	d.killDaemon()
	time.Sleep(200 * time.Millisecond)
	d.wait(t)
	tg.reads(t, "Time's up: pasta.")

	// The phone's answer gets back first. Without it nobody can know that it
	// rang, and then it rings again rather than never.
	time.Sleep(300 * time.Millisecond)
	d.killDaemon()
	time.Sleep(200 * time.Millisecond)
	d.wait(t)
	time.Sleep(1500 * time.Millisecond)
	select {
	case l := <-tg.seen:
		t.Fatalf("the phone also showed %q", l.Text)
	default:
	}
}

// Muting stops news, not what the user asked to be told.
func TestAMutedVoiceStillRingsATimer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AppData", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	saveVoicePrefs(voicePrefs{NotificationsMuted: true})
	if !loadVoicePrefs().NotificationsMuted {
		t.Fatal("not muted")
	}
	w, c := newWorld(t)
	r := feedback.New(noWork{})
	r.Quiet = quiet
	d := &fakeDesk{}
	d.here.Store(true)
	j := &voiceHub{ctl: c}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { j.tellNews(ctx, routerSource{r}, d); close(done) }()
	defer func() { cancel(); <-done }()

	r.Tell(control.WorkCard{ID: "card-1", Headline: "The cart is blue"})
	told := make(chan struct{})
	r.Remind("Time's up: tea.", time.Now(), func() { close(told) }, nil)
	select {
	case <-told:
	case <-time.After(5 * time.Second):
		t.Fatal("the timer was never told")
	}
	eventually(t, func() bool { return w.ttsCalls.Load() == 1 })
}
