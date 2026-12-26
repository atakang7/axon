package main

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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

// slowRec is a microphone that takes its time to stop, as real ones do.
type slowRec struct{ *testRec }

func (r slowRec) finish() []byte { time.Sleep(150 * time.Millisecond); return r.testRec.finish() }

// The voice ends while the user is still talking. The daemon has what was heard
// so far, after what they were owed already, and knows that the end is missing.
func TestWhatWasStillBeingSaidIsKept(t *testing.T) {
	for name, x := range map[string]struct {
		before bool   // they had just said something else
		pcm    []byte // what the microphone heard until then
		texts  []string
	}{
		"alone":             {pcm: loudPCM(250), texts: []string{""}},
		"after a wish":      {before: true, pcm: loudPCM(250), texts: []string{"make it blue", ""}},
		"nothing yet":       {pcm: make([]byte, 16000)},
		"nothing, but owed": {before: true, pcm: make([]byte, 16000), texts: []string{"make it blue"}},
	} {
		t.Run(name, func(t *testing.T) {
			said := &saidFile{dir: t.TempDir()}
			pcm := loudPCM(250)
			if !x.before {
				pcm = x.pcm
			}
			thinks := make(chan struct{}, 1)
			c := newVoiceCtl(voicePorts{
				startRec: func() (voiceRec, error) { r := slowRec{&testRec{pcm: pcm}}; pcm = x.pcm; return r, nil },
				stt:      func(context.Context, []byte) (string, error) { return "make it blue", nil },
				streamTurn: func(ctx context.Context, _ string, _ func(voicePlayer)) ([]byte, error) {
					thinks <- struct{}{}
					<-ctx.Done()
					return nil, ctx.Err()
				},
				sound: func(int) {}, show: func(vstate) {}, saveFailed: func([]byte) {},
				said: said,
			})
			go c.run()
			c.post(vevent{kind: evKeyDown})
			waitState(t, c, vRecording)
			if x.before {
				c.post(vevent{kind: evKeyUp})
				<-thinks
				c.post(vevent{kind: evKeyDown})
				waitState(t, c, vRecording)
			}
			c.quit()

			var got []string
			for _, file := range said.left() {
				words, err := atomicfile.Load[[]heldWord](file)
				if err != nil {
					t.Fatal(err)
				}
				for _, w := range *words {
					got = append(got, w.Text)
					if w.Cut != (w.Note != nil) || w.At.IsZero() {
						t.Errorf("cut off %v, at %v, with %d bytes of sound", w.Cut, w.At, len(w.Note))
					}
				}
			}
			if !slices.Equal(got, x.texts) {
				t.Errorf("kept %q, want %q", got, x.texts)
			}
		})
	}
}

// Half a wish is not acted on: whoever thinks about it is told the end is
// missing.
func TestHalfAWishIsMarked(t *testing.T) {
	held := []heldWord{{Note: []byte("a"), Cut: true}, {Note: []byte("b")}}
	hear := func(context.Context, []byte) (string, error) { return "delete the old page", nil }
	if err := hearAll(t.Context(), held, hear); err != nil {
		t.Fatal(err)
	}
	if held[0].Text != "delete the old page"+halfSaid || held[1].Text != "delete the old page" {
		t.Errorf("%q, then %q", held[0].Text, held[1].Text)
	}
}

// The power goes after the daemon has the words and before the file is gone, so
// the next voice hands them over again. By then they may be answered already.
func TestWordsHandedOverTwiceAreDoneOnce(t *testing.T) {
	m, start, _ := newSlowMind(t, 10*time.Millisecond)
	srv := httptest.NewServer(&feedback.Router{Held: start()})
	defer srv.Close()
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(srv.URL, "http://"))
	dir := t.TempDir()
	give := func(name string) {
		file := filepath.Join(dir, name)
		if err := atomicfile.Write(file, []byte(`[{"text":"make it blue"}]`), 0o600); err != nil {
			t.Fatal(err)
		}
		handOver(t.Context(), []string{file})
		if _, err := os.Stat(file); err == nil {
			t.Error("the file is still there")
		}
	}
	asked := func() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.asked) }
	give("1.json")
	m.hears(t, "done")
	give("1.json")
	time.Sleep(50 * time.Millisecond)
	if n := asked(); n != 1 {
		t.Fatalf("thought about %d times", n)
	}
	give("2.json") // the same words, said again
	eventually(t, func() bool { return asked() == 2 })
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
