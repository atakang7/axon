package phone

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/feedback"
)

// telegram is a stand-in for Telegram's servers: updates go in, and every
// call the plugin makes comes out.
type telegram struct {
	*httptest.Server
	ups   chan string
	calls chan string // "method body"
	mu    sync.Mutex
	next  int64
	kept  []string          // given out and not confirmed yet: given again
	fail  map[string]string // method -> one failing answer
	slow  time.Duration     // how late a sent message is confirmed
}

func newTelegram(t *testing.T) *telegram {
	g := &telegram{ups: make(chan string, 10), calls: make(chan string, 50), next: 100, fail: map[string]string{}}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Path, "/file/botT/") {
			io.WriteString(w, "bytes of "+strings.TrimPrefix(r.URL.Path, "/file/botT/"))
			return
		}
		method := strings.TrimPrefix(r.URL.Path, "/botT/")
		if method == "getUpdates" {
			var in struct{ Offset int64 }
			_ = json.Unmarshal(body, &in)
			if again := g.unconfirmed(in.Offset); again != "" {
				io.WriteString(w, `{"ok":true,"result":[`+again+`]}`)
				return
			}
			select {
			case u := <-g.ups:
				g.mu.Lock()
				g.kept = append(g.kept, u)
				g.mu.Unlock()
				io.WriteString(w, `{"ok":true,"result":[`+u+`]}`)
			case <-time.After(50 * time.Millisecond):
				io.WriteString(w, `{"ok":true,"result":[]}`)
			case <-r.Context().Done():
			}
			return
		}
		g.mu.Lock()
		bad := g.fail[method]
		delete(g.fail, method)
		g.next++
		id, slow := g.next, g.slow
		g.mu.Unlock()
		if bad != "" {
			io.WriteString(w, bad)
			return
		}
		g.calls <- method + " " + string(body)
		switch method {
		case "getMe":
			io.WriteString(w, `{"ok":true,"result":{"username":"my_axon_bot"}}`)
		case "getFile":
			io.WriteString(w, `{"ok":true,"result":{"file_path":"a.bin"}}`)
		case "sendMessage", "sendPhoto", "sendDocument":
			time.Sleep(slow)
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": id}})
		default:
			io.WriteString(w, `{"ok":true,"result":true}`)
		}
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *telegram) unconfirmed(offset int64) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	for more := true; more && len(g.kept) > 0; {
		select {
		case u := <-g.ups:
			g.kept = append(g.kept, u)
		default:
			more = false
		}
	}
	var left []string
	for _, u := range g.kept {
		var all []struct {
			ID int64 `json:"update_id"`
		}
		_ = json.Unmarshal([]byte("["+u+"]"), &all)
		if len(all) > 0 && all[len(all)-1].ID >= offset {
			left = append(left, u)
		}
	}
	g.kept = left
	return strings.Join(left, ",")
}

func (g *telegram) want(t *testing.T, parts ...string) string {
	t.Helper()
	select {
	case c := <-g.calls:
		for _, p := range parts {
			if !strings.Contains(c, p) {
				t.Fatalf("call %q lacks %q", c, p)
			}
		}
		return c
	case <-time.After(3 * time.Second):
		t.Fatalf("no call with %q", parts)
	}
	return ""
}

func (g *telegram) quiet(t *testing.T) {
	t.Helper()
	select {
	case c := <-g.calls:
		t.Fatalf("unexpected call %q", c)
	case <-time.After(150 * time.Millisecond):
	}
}

type fakeFeedback struct {
	news    chan feedback.News
	said    chan feedback.Words
	claimed sync.Map
}

func (f *fakeFeedback) Say(_ context.Context, w feedback.Words) (feedback.Receipt, error) {
	f.said <- w
	return feedback.Receipt{Line: "On it."}, nil
}

func (f *fakeFeedback) Claim(_ context.Context, id int64) bool {
	_, taken := f.claimed.LoadOrStore(id, true)
	return !taken
}

func (f *fakeFeedback) Listen(ctx context.Context, each func(feedback.News)) {
	for {
		select {
		case n := <-f.news:
			each(n)
		case <-ctx.Done():
			return
		}
	}
}

func (f *fakeFeedback) want(t *testing.T, w feedback.Words) {
	t.Helper()
	select {
	case got := <-f.said:
		if got != w {
			t.Fatalf("said %+v, want %+v", got, w)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("nothing was said, want %+v", w)
	}
}

func fast(t *testing.T) {
	g, l, p, w, s := grace, lookEvery, pollFor, pause, stopEvery
	stopEvery = 10 * time.Millisecond
	grace, lookEvery, pollFor, pause = 300*time.Millisecond, 10*time.Millisecond, time.Second, 10*time.Millisecond
	t.Cleanup(func() { grace, lookEvery, pollFor, pause, stopEvery = g, l, p, w, s })
}

func start(t *testing.T, p *Phone) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func TestTheChatIsTheWholeInterface(t *testing.T) {
	fast(t)
	g, f := newTelegram(t), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	dir := t.TempDir()
	p := &Phone{
		Feedback: f, Base: g.URL, File: filepath.Join(dir, "phone.json"), Pictures: filepath.Join(dir, "pics"),
		Away: func() bool { return true },
		Link: func(n feedback.News) string { return n.URL },
		Ask:  func(_ context.Context, s string) (string, error) { return "You said " + s, nil },
		Hear: func(_ context.Context, ogg []byte) (string, error) { return "heard " + string(ogg), nil },
	}
	start(t, p) // before the pairing: the daemon picks it up by itself
	if err := store(p.File, Pairing{Token: "T", Chat: 7}); err != nil {
		t.Fatal(err)
	}

	f.news <- feedback.News{ID: 1, Line: "shop: The cart is green.", CardID: "card-1", Machine: "lab", URL: "http://x/"}
	g.want(t, "sendMessage", `"chat_id":7`, "The cart is green.", "http://x/") // message 101

	g.ups <- `{"update_id":1,"message":{"message_id":5,"chat":{"id":7},"text":"darker","reply_to_message":{"message_id":101}}}`
	f.want(t, feedback.Words{Text: "darker", CardID: "card-1", Machine: "lab"})
	g.want(t, "setMessageReaction", `"message_id":5`)

	g.ups <- `{"update_id":2,"message_reaction":{"chat":{"id":7},"message_id":101,"new_reaction":[{"type":"emoji","emoji":"👍"}]}}`
	f.want(t, feedback.Words{Action: "approve", CardID: "card-1", Machine: "lab"})

	g.ups <- `{"update_id":3,"message":{"message_id":6,"chat":{"id":7},"voice":{"file_id":"v"}}}`
	g.want(t, "getFile")
	g.want(t, "sendChatAction")
	g.want(t, "sendMessage", "You said heard bytes of a.bin")

	g.ups <- `{"update_id":4,"message":{"message_id":9,"chat":{"id":7},"text":"undo it","reply_to_message":{"message_id":1,"text":"shop: Long ago."}}}`
	g.want(t, "sendChatAction")
	g.want(t, "sendMessage", "You said undo it", "shop: Long ago.")

	// A stranger who finds the bot gets nothing, not even an answer.
	g.ups <- `{"update_id":5,"message":{"message_id":7,"chat":{"id":8},"text":"stop everything"}}`
	g.quiet(t)

	g.ups <- `{"update_id":6,"message":{"message_id":8,"chat":{"id":7},"caption":"like this","photo":[{"file_id":"s"},{"file_id":"big"}],"reply_to_message":{"message_id":101}}}`
	g.want(t, "getFile", "big")
	w := <-f.said
	_, at, _ := strings.Cut(w.Text, "with it: ")
	if b, err := os.ReadFile(at); err != nil || string(b) != "bytes of a.bin" || !strings.HasPrefix(w.Text, "like this") {
		t.Fatalf("picture: %q %v", w.Text, err)
	}
	g.want(t, "setMessageReaction")

	// What was sent and handled survives a restart.
	pair, err := load(p.File)
	if err != nil || pair.After != 6 || pair.Sent[101].Card != "card-1" {
		t.Fatalf("pairing %+v %v", pair, err)
	}
}

func TestAnAnswerCanBeatTheConfirmationOfItsMessage(t *testing.T) {
	fast(t)
	g, f := newTelegram(t), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	g.slow = 200 * time.Millisecond
	file := filepath.Join(t.TempDir(), "phone.json")
	if err := store(file, Pairing{Token: "T", Chat: 7}); err != nil {
		t.Fatal(err)
	}
	start(t, &Phone{Feedback: f, Base: g.URL, File: file, Away: func() bool { return true },
		Ask: func(_ context.Context, s string) (string, error) { return "New wish: " + s, nil }})
	f.news <- feedback.News{ID: 1, Line: "Quick.", CardID: "card-1"}
	g.want(t, "sendMessage", "Quick.") // message 101
	g.ups <- `{"update_id":1,"message":{"message_id":5,"chat":{"id":7},"text":"darker","reply_to_message":{"message_id":101}}}`
	f.want(t, feedback.Words{Text: "darker", CardID: "card-1"})
}

func TestNewsGoesToThePhoneOnlyWhenTheComputerDidNotTellIt(t *testing.T) {
	fast(t)
	g, f := newTelegram(t), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	file := filepath.Join(t.TempDir(), "phone.json")
	if err := store(file, Pairing{Token: "T", Chat: 7}); err != nil {
		t.Fatal(err)
	}
	start(t, &Phone{Feedback: f, Base: g.URL, File: file, Away: func() bool { return false },
		Picture: func(context.Context, feedback.News) []byte { return []byte("png") }})

	f.news <- feedback.News{ID: 1, Line: "Spoken."}
	f.Claim(context.Background(), 1) // the voice was first
	f.news <- feedback.News{ID: 2, Line: "Nobody said this."}
	g.mu.Lock()
	g.fail["sendPhoto"] = `{"ok":false,"error_code":400,"description":"bad picture"}`
	g.fail["sendMessage"] = `{"ok":false,"error_code":429,"description":"slow down"}`
	g.mu.Unlock()
	f.news <- feedback.News{ID: 3, Line: "With a picture.", Picture: "a.png"}
	got := g.want(t, "sendMessage") + g.want(t, "sendMessage")
	if !strings.Contains(got, "Nobody said this.") || !strings.Contains(got, "With a picture.") {
		t.Fatalf("sent %q", got)
	}
	g.quiet(t)
}

func TestOnlyTheOneWhoOpensTheLinkIsPaired(t *testing.T) {
	fast(t)
	g := newTelegram(t)
	file := filepath.Join(t.TempDir(), "phone.json")
	links := make(chan string, 1)
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { done <- Pair(ctx, Bot{Token: "T", Base: g.URL}, file, func(l string) { links <- l }) }()
	link := <-links
	code, ok := strings.CutPrefix(link, "https://t.me/my_axon_bot?start=")
	if !ok || len(code) != 32 {
		t.Fatalf("link %q", link)
	}
	g.ups <- `{"update_id":1,"message":{"message_id":1,"chat":{"id":8,"type":"private"},"text":"/start guess"}}`
	g.ups <- `{"update_id":2,"message":{"message_id":2,"chat":{"id":7,"type":"private"},"text":"/start ` + code + `"}}`
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if p, err := load(file); err != nil || p.Chat != 7 || p.Token != "T" || p.After != 2 {
		t.Fatalf("paired %+v %v", p, err)
	}
}

func TestTheTokenNeverShowsInAnError(t *testing.T) {
	_, err := Bot{Token: "SECRET", Base: "http://127.0.0.1:1"}.name(context.Background())
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("error %v", err)
	}
}
