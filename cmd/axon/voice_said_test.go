package main

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/feedback"
)

// Axon Voice ends in the middle of a turn. What the user said is answered by
// the daemon, once, and what was being done is not done again.
func TestWhatIsSaidOutlivesTheVoiceThatHeardIt(t *testing.T) {
	hold := errHold
	errHold = 10 * time.Millisecond
	defer func() { errHold = hold }()
	for name, x := range map[string]struct {
		hears, begins bool
		then          int    // what ends the turn
		told          string // by the daemon afterwards, if anything is left
	}{
		"while it listens to the recording": {then: evQuit, told: "done"},
		"while it thinks":                   {hears: true, then: evQuit, told: "done"},
		"while it does something":           {hears: true, begins: true, then: evQuit, told: "cut off in the middle of what you asked: “make it blue”"},
		"the user stopped it":               {hears: true, then: evStop},
	} {
		t.Run(name, func(t *testing.T) {
			said := &saidFile{dir: t.TempDir()}
			at := make(chan struct{}, 1)
			c := newVoiceCtl(voicePorts{
				startRec: func() (voiceRec, error) { return &testRec{pcm: loudPCM(250)}, nil },
				stt: func(ctx context.Context, _ []byte) (string, error) {
					if !x.hears {
						at <- struct{}{}
						<-ctx.Done()
						return "", ctx.Err()
					}
					return "make it blue", nil
				},
				streamTurn: func(ctx context.Context, _ string, _ func(voicePlayer)) ([]byte, error) {
					if x.begins {
						said.begin()
					}
					at <- struct{}{}
					<-ctx.Done()
					return nil, ctx.Err()
				},
				sound: func(int) {}, show: func(vstate) {}, saveFailed: func([]byte) {},
				said: said,
			})
			ended := make(chan struct{})
			go func() { c.run(); close(ended) }()
			c.post(vevent{kind: evKeyDown})
			waitState(t, c, vRecording)
			c.post(vevent{kind: evKeyUp})
			<-at
			c.post(vevent{kind: x.then})
			if x.then == evStop {
				waitState(t, c, vIdle)
				c.post(vevent{kind: evQuit})
			}
			<-ended

			left := (&saidFile{dir: said.dir}).left()
			if x.told == "" {
				if len(left) != 0 {
					t.Fatalf("it would be answered after a stop: %v", left)
				}
				return
			}
			m, start, _ := newSlowMind(t, 10*time.Millisecond)
			t.Setenv("AXON_ENV_LISTEN", freeAddr(t)) // the daemon is not up yet
			ctx, off := context.WithTimeout(t.Context(), 50*time.Millisecond)
			handOver(ctx, left)
			off()
			if len(said.left()) != 1 {
				t.Fatal("let go of before the daemon had it")
			}
			srv := httptest.NewServer(&feedback.Router{Held: start()})
			defer srv.Close()
			t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(srv.URL, "http://"))
			handOver(t.Context(), left)
			m.hears(t, x.told)
			if len(said.left()) != 0 {
				t.Error("still there, so it would be answered again")
			}
			m.mu.Lock()
			defer m.mu.Unlock()
			if x.begins && len(m.asked) != 0 {
				t.Errorf("done again from the start: %q", m.asked)
			}
		})
	}
}

// Whatever is answered leaves nothing behind.
func TestAnAnsweredTurnLeavesNothing(t *testing.T) {
	w, c := newWorld(t)
	said := &saidFile{dir: t.TempDir()}
	said.hold(heldWord{Text: "make it blue"})
	if len(said.left()) != 1 {
		t.Fatal("it was not kept")
	}
	c.p.said = said
	talk(c)
	w.waitRouted(t, 1) // before that nothing is there either
	eventually(t, func() bool { return c.get() == vIdle && len(said.left()) == 0 })
}

// The file with the words can't be read for a moment, as while a virus scan
// has it. They were thrown away then.
func TestWordsInAFileInUseStillReachTheDaemon(t *testing.T) {
	file := filepath.Join(t.TempDir(), "1.json")
	if err := os.Symlink(file, file); err != nil {
		t.Skip("no links here: ", err)
	}
	m, start, _ := newSlowMind(t, 10*time.Millisecond)
	srv := httptest.NewServer(&feedback.Router{Held: start()})
	defer srv.Close()
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(srv.URL, "http://"))
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = atomicfile.Write(file, []byte(`[{"text":"make it blue"}]`), 0o600)
	}()
	handOver(t.Context(), []string{file})
	m.hears(t, "done")
}
