package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// What a talk with the voice promises, whatever the devices, the network and
// the model do.

// talked is a talk with a pretend microphone, speaker and mind.
type talked struct {
	*voiceCtl
	mu    sync.Mutex
	kept  []string // handed on, to be answered later
	asked []string
	said  *saidFile
	quit  func()
}

func (k *talked) asks() []string { k.mu.Lock(); defer k.mu.Unlock(); return slices.Clone(k.asked) }
func (k *talked) keeps() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return strings.Join(k.kept, " ")
}

func converse(t *testing.T, change func(k *talked, p *voicePorts)) *talked {
	t.Helper()
	k := &talked{said: &saidFile{dir: t.TempDir()}}
	p := voicePorts{
		startRec: func() (voiceRec, error) { return &testRec{pcm: loudPCM(250)}, nil },
		stt:      func(context.Context, []byte) (string, error) { return "wish", nil },
		streamTurn: func(_ context.Context, text string, _ func(voicePlayer)) ([]byte, error) {
			k.mu.Lock()
			defer k.mu.Unlock()
			k.asked = append(k.asked, text)
			return nil, nil
		},
		tts: func(_ context.Context, _ string, out func([]byte)) error {
			out(make([]byte, playLead))
			return nil
		},
		newPlayer: func(int) (voicePlayer, error) {
			p := newFakeVoicePlayer()
			return p, nil
		},
		keep: func(said []heldWord) error {
			k.mu.Lock()
			defer k.mu.Unlock()
			for _, w := range said {
				k.kept = append(k.kept, wordOf(w))
			}
			return nil
		},
		sound: func(int) {}, show: func(vstate) {}, saveFailed: func([]byte) {},
		said: k.said,
	}
	if change != nil {
		change(k, &p)
	}
	k.voiceCtl = newVoiceCtl(p)
	go k.run()
	k.quit = sync.OnceFunc(k.voiceCtl.quit)
	t.Cleanup(k.quit)
	return k
}

// mic is a microphone that can be pulled out.
type mic struct {
	pcm  []byte
	dead atomic.Bool
}

func (m *mic) finish() []byte { return m.pcm }
func (m *mic) stalled() bool  { return m.dead.Load() }

func wordOf(w heldWord) string {
	if w.Text == "" {
		return "(sound)"
	}
	return w.Text
}

func shortErrors(t *testing.T) {
	was := errHold
	errHold = 10 * time.Millisecond
	t.Cleanup(func() { errHold = was })
}

// Three wishes in a row, each before the one before it was answered, and then
// something goes wrong: none of them is lost.
func TestEveryWishOfARowSurvives(t *testing.T) {
	shortErrors(t)
	for _, how := range []string{"answered", "no transcript", "no answer", "microphone gone", "microphone gone, no answer", "voice ended"} {
		for _, wishes := range []int{2, 3} {
			t.Run(how+strings.Repeat(", again", wishes-1), func(t *testing.T) {
				names := []string{"blue", "tests", "ship"}[:wishes]
				busy := make(chan struct{}, 9)
				var clips, heard atomic.Int32
				var broken, gone atomic.Bool
				var last atomic.Pointer[mic]
				k := converse(t, func(k *talked, p *voicePorts) {
					answer := p.streamTurn
					p.startRec = func() (voiceRec, error) {
						r := &mic{pcm: loudPCM(250 * int(clips.Add(1)))}
						last.Store(r)
						return r, nil
					}
					p.stt = func(ctx context.Context, _ []byte) (string, error) {
						n := int(heard.Add(1))
						if n == wishes && (how == "no transcript" || how == "voice ended") {
							busy <- struct{}{}
							if how == "voice ended" {
								<-ctx.Done()
							}
							return "", errors.New("no network")
						}
						return names[min(n, wishes)-1], nil
					}
					p.streamTurn = func(ctx context.Context, text string, out func(voicePlayer)) ([]byte, error) {
						if int(heard.Load()) < wishes && !gone.Load() {
							busy <- struct{}{}
							<-ctx.Done()
							return nil, ctx.Err()
						}
						if broken.Load() {
							return nil, errors.New("no network")
						}
						return answer(ctx, text, out)
					}
				})
				broken.Store(strings.HasSuffix(how, "no answer"))
				for range wishes - 1 {
					talk(k.voiceCtl)
					<-busy
				}
				if strings.HasPrefix(how, "microphone gone") {
					k.post(vevent{kind: evKeyDown})
					waitState(t, k.voiceCtl, vRecording)
					gone.Store(true)
					last.Load().dead.Store(true)
					names = names[:wishes-1] // half a sentence is only kept for a retry
				} else {
					talk(k.voiceCtl)
				}
				has := func(where string) bool {
					for _, n := range names {
						if !strings.Contains(where, n) && (len(names) < wishes || n != names[wishes-1] || !strings.Contains(where, "(sound)")) {
							return false
						}
					}
					return true
				}
				where := func() string {
					switch how {
					case "answered":
						if a := k.asks(); len(a) > 0 {
							// The conversation has the ones before.
							if !strings.HasPrefix(a[0], stillOwed) {
								t.Errorf("asked %q, not told of what was cut off", a[0])
							}
							return a[0] + " " + strings.Join(names[:wishes-1], " ")
						}
						return ""
					case "microphone gone":
						if a := k.asks(); len(a) > 0 {
							if owed := strings.HasPrefix(a[0], stillOwed); owed != (wishes > 2) {
								t.Errorf("asked %q", a[0])
							}
							return a[0] + " " + strings.Join(names[:wishes-2], " ")
						}
						return ""
					case "voice ended":
						return ""
					}
					return k.keeps()
				}
				if how == "voice ended" {
					<-busy
					k.quit()
					var left []string
					for _, w := range k.said.words {
						left = append(left, wordOf(w))
					}
					if all := strings.Join(left, " "); !has(all) {
						t.Errorf("left for the next voice: %q, want %q", all, names)
					}
					return
				}
				for end := time.Now().Add(2 * time.Second); !has(where()); time.Sleep(time.Millisecond) {
					if time.Now().After(end) {
						t.Fatalf("got through: %q, want %q", where(), names)
					}
				}
			})
		}
	}
}

// Whatever breaks ends its own turn, and the next one works.
func TestWhatBreaksOnlyEndsItsTurn(t *testing.T) {
	shortErrors(t)
	for _, what := range []string{"microphone", "transcript", "mind", "words", "speaker", "own voice", "kept words"} {
		t.Run(what, func(t *testing.T) {
			var broke atomic.Bool
			breaks := func(it string) {
				if it == what && broke.CompareAndSwap(false, true) {
					panic("it broke")
				}
			}
			k := converse(t, func(k *talked, p *voicePorts) {
				was := *p
				p.startRec = func() (voiceRec, error) { breaks("microphone"); return was.startRec() }
				p.stt = func(ctx context.Context, w []byte) (string, error) {
					breaks("transcript")
					if what == "own voice" && !broke.Load() {
						return "", errors.New("no network")
					}
					return was.stt(ctx, w)
				}
				p.streamTurn = func(ctx context.Context, s string, out func(voicePlayer)) ([]byte, error) {
					breaks("mind")
					return was.streamTurn(ctx, s, out)
				}
				p.tts = func(ctx context.Context, s string, out func([]byte)) error {
					breaks("words")
					return was.tts(ctx, s, out)
				}
				p.newPlayer = func(r int) (voicePlayer, error) { breaks("speaker"); return was.newPlayer(r) }
				p.plain = func(context.Context, string) { breaks("own voice") }
				p.held = func(context.Context) []heldWord { breaks("kept words"); return nil }
			})
			if what == "words" || what == "speaker" {
				k.post(vevent{kind: evSpeak, text: "a line"})
			} else {
				talk(k.voiceCtl)
			}
			for end := time.Now().Add(2 * time.Second); !broke.Load(); time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("nothing broke")
				}
			}
			before := len(k.asks())
			waitState(t, k.voiceCtl, vIdle)
			talk(k.voiceCtl)
			for end := time.Now().Add(2 * time.Second); len(k.asks()) == before; time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("it doesn't answer any more")
				}
			}
		})
	}
}

// The first wish is slow to let go, and the second is cut off while it waits
// for that: the third still tells of both.
func TestTheThirdWishKnowsOfTheFirst(t *testing.T) {
	shortErrors(t)
	begun, let := make(chan struct{}), make(chan struct{})
	var turns, heard atomic.Int32
	k := converse(t, func(k *talked, p *voicePorts) {
		answer := p.streamTurn
		p.stt = func(context.Context, []byte) (string, error) {
			return []string{"blue", "tests", "ship"}[heard.Add(1)-1], nil
		}
		p.streamTurn = func(ctx context.Context, text string, out func(voicePlayer)) ([]byte, error) {
			if turns.Add(1) == 1 {
				close(begun)
				<-let // whatever ctx says
				return nil, ctx.Err()
			}
			return answer(ctx, text, out)
		}
	})
	talk(k.voiceCtl)
	<-begun
	talk(k.voiceCtl)
	for heard.Load() < 2 || k.get() != vRouting {
		time.Sleep(time.Millisecond)
	}
	talk(k.voiceCtl)
	for heard.Load() < 3 || k.get() != vRouting {
		time.Sleep(time.Millisecond)
	}
	close(let)
	for end := time.Now().Add(2 * time.Second); len(k.asks()) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never asked")
		}
	}
	if got, want := k.asks()[0], stillOwed+"tests\nship"; got != want {
		t.Errorf("asked %q, want %q", got, want)
	}
}
