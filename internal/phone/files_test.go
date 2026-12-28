package phone

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

func paired(t *testing.T, g *place, heard chan string) *Phone {
	fast(t)
	dir := t.TempDir()
	p := &Phone{Feedback: &fakeFeedback{}, Kinds: g.kinds(), Known: stream.New(), Pictures: filepath.Join(dir, "sent"),
		Away: func() bool { return true },
		Ask:  func(_ context.Context, s string) (string, error) { heard <- s; return "Done.", nil }}
	if err := p.Known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWhatTheUserSendsIsOneWish(t *testing.T) {
	g, heard := newPlace(), make(chan string, 9)
	p := paired(t, g, heard)
	if err := os.MkdirAll(p.Pictures, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(p.Pictures, "old.jpg")
	_ = os.WriteFile(old, []byte("x"), 0o600)
	_ = os.Chtimes(old, time.Now().Add(-keepFiles-time.Hour), time.Now().Add(-keepFiles-time.Hour))
	start(t, p)

	g.ups <- Event{Mark: 3, ID: "a", Text: "make it like these", Files: []File{{Ref: "p1"}, {Ref: "p2"}, {Ref: "p3"}}}
	got := <-heard
	if n := strings.Count(got, ".jpg"); n != 3 || !strings.HasPrefix(got, "make it like these") {
		t.Fatalf("heard %q", got)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("a picture from long ago is still there")
	}

	g.ups <- Event{Mark: 4, ID: "b", Text: "fill this in", Files: []File{{Ref: "d", Name: `../..\my tax: 2026.pdf`}}}
	got = <-heard
	_, at, _ := strings.Cut(got, "with it: ")
	if b, err := os.ReadFile(at); err != nil || string(b) != "bytes of d" || filepath.Dir(at) != p.Pictures || !strings.HasSuffix(at, "-my-tax--2026.pdf") {
		t.Fatalf("kept at %q: %q %v", at, b, err)
	}
	for len(g.calls) > 0 {
		<-g.calls
	}
	g.ups <- Event{Mark: 5, ID: "c"} // a sticker
	for c := ""; !strings.HasPrefix(c, "Say"); {
		select {
		case c = <-g.calls:
		case <-time.After(3 * time.Second):
			t.Fatal("a sticker got no answer at all")
		}
	}
}

// The network goes away just when the answer is ready.
func TestAnAnswerSurvivesALostNetwork(t *testing.T) {
	g, heard := newPlace(), make(chan string, 9)
	p := paired(t, g, heard)
	g.fail["Say"] = errors.New("bad gateway")
	start(t, p)
	g.ups <- Event{Mark: 1, ID: "a", Text: "do it"}
	<-heard
	g.want(t, "Typing")
	g.want(t, "Say Done.")
}

func TestSendingAFileToThePhone(t *testing.T) {
	g, heard := newPlace(), make(chan string, 9)
	p := paired(t, g, heard)
	pic, doc := filepath.Join(t.TempDir(), "screen.png"), filepath.Join(t.TempDir(), "plan.pdf")
	_ = os.WriteFile(pic, []byte("PNG!"), 0o600)
	_ = os.WriteFile(doc, []byte("PDF!"), 0o600)
	_ = Disconnect(p.Known)
	if err := p.Send(context.Background(), pic); err == nil {
		t.Error("sent to nobody")
	}
	_ = p.Known.Say(chatKey, pairing)
	if err := p.Send(context.Background(), pic); err != nil {
		t.Fatal(err)
	}
	g.want(t, "Show PNG!")
	if err := p.Send(context.Background(), doc); err != nil {
		t.Fatal(err)
	}
	g.want(t, "Give plan.pdf PDF!")
	// A picture that is too long to be shown arrives as a file.
	g.mu.Lock()
	g.fail["Show"] = ErrRefused
	g.mu.Unlock()
	if err := p.Send(context.Background(), pic); err != nil {
		t.Fatal(err)
	}
	g.want(t, "Give screen.png PNG!")
	big := filepath.Join(t.TempDir(), "film.mov")
	_ = os.WriteFile(big, nil, 0o600)
	_ = os.Truncate(big, 6<<20)
	if err := p.Send(context.Background(), big); err == nil || err.Error() != "Smoke takes files up to 5 MB" {
		t.Error(err)
	}
	for _, bad := range []string{t.TempDir(), filepath.Join(t.TempDir(), "gone")} {
		if err := p.Send(context.Background(), bad); err == nil {
			t.Errorf("%s was sent", bad)
		}
	}
}

// offline is a chat whose network is away until back.
type offline struct {
	*place
	back time.Time
}

var errAway = errors.New("no network")

func (o offline) Fetch(ctx context.Context, ref string) ([]byte, error) {
	if time.Now().Before(o.back) {
		return nil, errAway
	}
	return o.place.Fetch(ctx, ref)
}

func (o offline) Say(ctx context.Context, text, to string, ask bool) (string, error) {
	if time.Now().Before(o.back) {
		return "", errAway
	}
	return o.place.Say(ctx, text, to, ask)
}

// The network goes away while a picture or a voice note is fetched: the user
// sent it once, and that is enough, however long it takes.
func TestWhatWasSentOutlivesALostNetwork(t *testing.T) {
	for _, away := range []time.Duration{30, 250, 350, 700} { // whatever it is doing when the network is back
		for _, sent := range []Event{
			{Mark: 1, ID: "a", Text: "like this", Files: []File{{Ref: "pic"}}},
			{Mark: 1, ID: "a", Voice: "note"},
		} {
			t.Run(fmt.Sprint(int(away), sent.Voice), func(t *testing.T) {
				g, heard := newPlace(), make(chan string, 9)
				p := paired(t, g, heard)
				p.Hear = func(_ context.Context, b []byte) (string, error) { return string(b), nil }
				chat := offline{g, time.Now().Add(away * time.Millisecond)}
				p.heard(t.Context(), chat, sent, func() bool { return true })
				select {
				case got := <-heard:
					if !strings.HasPrefix(got, "like this") && got != "bytes of note" {
						t.Fatalf("heard %q", got)
					}
				default:
					t.Fatal("what was sent is lost")
				}
				for len(g.calls) > 0 {
					if c := <-g.calls; strings.Contains(c, "again?") {
						t.Fatalf("the user is asked to repeat it: %s", c)
					}
				}
			})
		}
	}
}

// A file the user asked for comes, also when the network drops at that moment.
func TestAFileIsSentAgainAfterALostNetwork(t *testing.T) {
	g := newPlace()
	p := paired(t, g, nil)
	for name, how := range map[string]string{"a.pdf": "Give", "a.png": "Show"} {
		at := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(at, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		g.fail[how] = errAway
		if err := p.Send(t.Context(), at); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		g.want(t, how)
	}
}

// That something didn't work is news too: if it can't be said now, it is kept.
func TestWhatWentWrongIsNotLost(t *testing.T) {
	g := newPlace()
	p := paired(t, g, nil)
	p.Ask = func(context.Context, string) (string, error) { return "", errors.New("the shop is gone") }
	kept := make(chan string, 1)
	p.Got = func(line string, told bool) {
		if !told {
			kept <- line
		}
	}
	p.heard(t.Context(), offline{g, time.Now().Add(time.Hour)}, Event{Mark: 1, ID: "a", Text: "do it"}, func() bool { return true })
	select {
	case got := <-kept:
		if got != "the shop is gone" {
			t.Fatalf("kept %q", got)
		}
	default:
		t.Fatal("lost")
	}
}

// Whoever sees a typo corrects the message instead of writing another.
func TestACorrectedMessageCounts(t *testing.T) {
	g, heard := newPlace(), make(chan string, 9)
	start(t, paired(t, g, heard))
	g.ups <- Event{Mark: 1, ID: "a", Text: "make the shop read"}
	if got := <-heard; got != "make the shop read" {
		t.Fatal(got)
	}
	g.ups <- Event{Mark: 2, ID: "a", Text: "make the shop read", Edited: true} // nothing the user did
	g.ups <- Event{Mark: 3, ID: "a", Text: "make the shop red", Edited: true}
	if got := <-heard; !strings.Contains(got, "corrected") || !strings.HasSuffix(got, "make the shop red") {
		t.Fatal(got)
	}
}
