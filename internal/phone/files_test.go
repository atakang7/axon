package phone

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func paired(t *testing.T, g *telegram, heard chan string) *Phone {
	fast(t)
	wait := albumWait
	albumWait = 0
	t.Cleanup(func() { albumWait = wait })
	dir := t.TempDir()
	p := &Phone{Feedback: &fakeFeedback{}, Base: g.URL, File: filepath.Join(dir, "phone.json"), Pictures: filepath.Join(dir, "sent"),
		Away: func() bool { return true },
		Ask:  func(_ context.Context, s string) (string, error) { heard <- s; return "Done.", nil }}
	if err := store(p.File, Pairing{Token: "T", Chat: 7}); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWhatTheUserSendsIsOneWish(t *testing.T) {
	g, heard := newTelegram(t), make(chan string, 9)
	p := paired(t, g, heard)
	if err := os.MkdirAll(p.Pictures, 0o700); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(p.Pictures, "old.jpg")
	_ = os.WriteFile(old, []byte("x"), 0o600)
	_ = os.Chtimes(old, time.Now().Add(-keepFiles-time.Hour), time.Now().Add(-keepFiles-time.Hour))
	start(t, p)

	// Telegram sends an album as one message for each picture, here in two parts.
	g.ups <- `{"update_id":1,"message":{"message_id":5,"chat":{"id":7},"media_group_id":"a","caption":"make it like these","photo":[{"file_id":"p1"}]}},
		{"update_id":2,"message":{"message_id":6,"chat":{"id":7},"media_group_id":"a","photo":[{"file_id":"p2"}]}}`
	g.ups <- `{"update_id":3,"message":{"message_id":7,"chat":{"id":7},"media_group_id":"a","photo":[{"file_id":"p3"}]}}`
	got := <-heard
	if n := strings.Count(got, ".jpg"); n != 3 || !strings.HasPrefix(got, "make it like these") {
		t.Fatalf("heard %q", got)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("a picture from long ago is still there")
	}

	g.ups <- `{"update_id":4,"message":{"message_id":8,"chat":{"id":7},"caption":"fill this in","document":{"file_id":"d","file_name":"../..\\my tax: 2026.pdf"}}}`
	got = <-heard
	_, at, _ := strings.Cut(got, "with it: ")
	if b, err := os.ReadFile(at); err != nil || string(b) != "bytes of a.bin" || filepath.Dir(at) != p.Pictures || !strings.HasSuffix(at, "-my-tax--2026.pdf") {
		t.Fatalf("kept at %q: %q %v", at, b, err)
	}
	select {
	case more := <-heard:
		t.Fatalf("the album became another wish: %q", more)
	default:
	}
	for len(g.calls) > 0 {
		<-g.calls
	}
	g.ups <- `{"update_id":5,"message":{"message_id":9,"chat":{"id":7}}}` // a sticker
	for c := ""; !strings.HasPrefix(c, "sendMessage"); {
		select {
		case c = <-g.calls:
		case <-time.After(3 * time.Second):
			t.Fatal("a sticker got no answer at all")
		}
	}
}

// The network goes away just when the answer is ready.
func TestAnAnswerSurvivesALostNetwork(t *testing.T) {
	g, heard := newTelegram(t), make(chan string, 9)
	p := paired(t, g, heard)
	g.fail["sendMessage"] = "bad gateway"
	start(t, p)
	g.ups <- `{"update_id":1,"message":{"message_id":5,"chat":{"id":7},"text":"do it"}}`
	<-heard
	g.want(t, "sendChatAction")
	g.want(t, "sendMessage", "Done.")
}

func TestSendingAFileToThePhone(t *testing.T) {
	g, heard := newTelegram(t), make(chan string, 9)
	p := paired(t, g, heard)
	pic, doc := filepath.Join(t.TempDir(), "screen.png"), filepath.Join(t.TempDir(), "plan.pdf")
	_ = os.WriteFile(pic, []byte("PNG!"), 0o600)
	_ = os.WriteFile(doc, []byte("PDF!"), 0o600)
	if err := p.Send(context.Background(), pic); err == nil {
		t.Error("sent to nobody")
	}
	p.pair = Pairing{Token: "T", Chat: 7}
	if err := p.Send(context.Background(), pic); err != nil {
		t.Fatal(err)
	}
	g.want(t, "sendPhoto", "PNG!")
	if err := p.Send(context.Background(), doc); err != nil {
		t.Fatal(err)
	}
	g.want(t, "sendDocument", "PDF!", `filename="plan.pdf"`)
	// A picture that is too long for Telegram arrives as a file.
	g.mu.Lock()
	g.fail["sendPhoto"] = `{"ok":false,"error_code":400,"description":"PHOTO_INVALID_DIMENSIONS"}`
	g.mu.Unlock()
	if err := p.Send(context.Background(), pic); err != nil {
		t.Fatal(err)
	}
	g.want(t, "sendDocument", "PNG!")
	for _, bad := range []string{t.TempDir(), filepath.Join(t.TempDir(), "gone")} {
		if err := p.Send(context.Background(), bad); err == nil {
			t.Errorf("%s was sent", bad)
		}
	}
}
