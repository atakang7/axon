package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/atakang7/axon/v2/internal/phone"
)

// server is a stand-in for Telegram's.
type server struct {
	*httptest.Server
	mu    sync.Mutex
	ups   []string // each one update, not confirmed yet
	ids   []int64
	calls []string
	fail  map[string]string
}

func start(t *testing.T) *server {
	wait, fwd, p := albumWait, forwardWait, pause
	albumWait, forwardWait, pause = 60*time.Millisecond, 60*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { albumWait, forwardWait, pause = wait, fwd, p })
	g := &server{fail: map[string]string{}}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.URL.Path == "/file/botT/a.bin" {
			io.WriteString(w, "the bytes")
			return
		}
		method := strings.TrimPrefix(r.URL.Path, "/botT/")
		g.mu.Lock()
		defer g.mu.Unlock()
		if bad := g.fail[method]; bad != "" {
			delete(g.fail, method)
			io.WriteString(w, bad)
			return
		}
		switch method {
		case "getUpdates":
			var in struct{ Offset int64 }
			_ = json.Unmarshal(body, &in)
			for len(g.ids) > 0 && g.ids[0] < in.Offset { // confirmed: gone for good
				g.ids, g.ups = g.ids[1:], g.ups[1:]
			}
			io.WriteString(w, `{"ok":true,"result":[`+strings.Join(g.ups, ",")+`]}`)
			return
		case "getMe":
			io.WriteString(w, `{"ok":true,"result":{"username":"my_axon_bot"}}`)
		case "getFile":
			io.WriteString(w, `{"ok":true,"result":{"file_path":"a.bin"}}`)
		case "sendMessage", "sendPhoto", "sendDocument":
			io.WriteString(w, `{"ok":true,"result":{"message_id":101}}`)
		default:
			io.WriteString(w, `{"ok":true,"result":true}`)
		}
		g.calls = append(g.calls, method+" "+string(body))
	}))
	t.Cleanup(g.Close)
	return g
}

func (g *server) add(id int64, rest string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.ids, g.ups = append(g.ids, id), append(g.ups, fmt.Sprintf(`{"update_id":%d,%s}`, id, rest))
}

func (g *server) next(t *testing.T, after int64) []phone.Event {
	t.Helper()
	evs, err := Kind(g.URL).Open("T", "7").Next(context.Background(), after, 0)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

func TestWhatTheUserDoesInTelegram(t *testing.T) {
	g := start(t)
	g.add(1, `"message":{"message_id":5,"chat":{"id":7},"text":"darker","reply_to_message":{"message_id":101,"caption":"The cart"}}`)
	g.add(2, `"message":{"message_id":7,"chat":{"id":8},"text":"stop everything"}`) // a stranger
	g.add(3, `"message_reaction":{"chat":{"id":7},"message_id":101,"new_reaction":[{"type":"emoji","emoji":"👍"}]}`)
	g.add(4, `"message_reaction":{"chat":{"id":7},"message_id":101,"new_reaction":[{"type":"emoji","emoji":"👎"}]}`)
	g.add(5, `"message_reaction":{"chat":{"id":7},"message_id":101,"new_reaction":[]}`)
	g.add(6, `"message":{"message_id":8,"chat":{"id":7},"voice":{"file_id":"v"}}`)
	g.add(7, `"message":{"message_id":9,"chat":{"id":7},"caption":"this","photo":[{"file_id":"small"},{"file_id":"big"}]}`)
	g.add(8, `"message":{"message_id":10,"chat":{"id":7},"document":{"file_id":"d","file_name":"a.pdf"}}`)
	g.add(9, `"message":{"message_id":11,"chat":{"id":7},"text":"/start"}`)
	g.add(10, `"edited_message":{"message_id":5,"chat":{"id":7},"text":"lighter"}`)
	g.add(11, `"edited_message":{"message_id":7,"chat":{"id":8},"text":"stop it"}`) // a stranger
	g.add(12, `"edited_message":{"message_id":12,"chat":{"id":7},"location":{}}`)
	want := []phone.Event{
		{Mark: 1, ID: "5", Text: "darker", ReplyTo: "101", Was: "The cart"},
		{Mark: 2},
		{Mark: 3, ID: "101", Feel: 1},
		{Mark: 4, ID: "101", Feel: -1},
		{Mark: 5},
		{Mark: 6, ID: "8", Voice: "v"},
		{Mark: 7, ID: "9", Text: "this", Files: []phone.File{{Ref: "big"}}},
		{Mark: 8, ID: "10", Files: []phone.File{{Ref: "d", Name: "a.pdf"}}},
		{Mark: 9},
		{Mark: 10, ID: "5", Text: "lighter", Edited: true},
		{Mark: 11},
		{Mark: 12},
	}
	if got := g.next(t, 0); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}

// An album is one message for each picture, and they can come apart. Until it
// is handled it must stay with Telegram: a stop here would lose it.
func TestAnAlbumIsOneWishAndIsNotLost(t *testing.T) {
	g := start(t)
	pic := func(id int64, more string) {
		g.add(id, fmt.Sprintf(`"message":{"message_id":%d,"chat":{"id":7},"media_group_id":"a",%s"photo":[{"file_id":"p%d"}]}`, id, more, id))
	}
	pic(1, `"caption":"like these",`)
	time.AfterFunc(30*time.Millisecond, func() { pic(2, ""); pic(3, "") })
	for range 2 {
		got := g.next(t, 0)
		if len(got) != 1 || got[0].Mark != 3 || len(got[0].Files) != 3 || got[0].Text != "like these" {
			t.Fatalf("%+v", got)
		}
	}
	if got := g.next(t, 3); len(got) != 0 {
		t.Fatalf("it came again: %+v", got)
	}
}

func TestWhatIsSentToTelegram(t *testing.T) {
	g := start(t)
	c, ctx := Kind(g.URL).Open("T", "7"), context.Background()
	if id, err := c.Say(ctx, "What should change?", "5", true); id != "101" || err != nil {
		t.Fatal(id, err)
	}
	_, _ = c.Show(ctx, []byte("PNG!"), "The cart is blue")
	_, _ = c.Give(ctx, "plan.pdf", []byte("PDF!"))
	_ = c.Nod(ctx, "5")
	c.Typing(ctx)
	if b, err := c.Fetch(ctx, "v"); string(b) != "the bytes" || err != nil {
		t.Fatalf("%q %v", b, err)
	}
	for _, call := range g.calls {
		if strings.Contains(call, "disable_notification") {
			t.Errorf("%q makes no sound", call)
		}
	}
	_, _ = c.Hushed().Say(ctx, "The blog is ready", "", false)
	_, _ = c.Hushed().Show(ctx, []byte("PNG!"), "The blog is ready")
	for i, parts := range [][]string{
		{"sendMessage", `"chat_id":7`, `"message_id":5`, `"force_reply":true`},
		{"sendPhoto", "PNG!", "The cart is blue"},
		{"sendDocument", "PDF!", `filename="plan.pdf"`},
		{"setMessageReaction", `"message_id":5`, "👌"},
		{"sendChatAction", "typing"},
		{"getFile", `"v"`},
		{"sendMessage", "The blog is ready", `"disable_notification":true`},
		{"sendPhoto", "The blog is ready", "disable_notification"},
	} {
		for _, p := range parts {
			if !strings.Contains(g.calls[i], p) {
				t.Errorf("call %d %q lacks %q", i, g.calls[i], p)
			}
		}
	}
	for code, final := range map[int]bool{400: true, 429: false, 500: false} {
		g.fail["sendMessage"] = fmt.Sprintf(`{"ok":false,"error_code":%d,"description":"no"}`, code)
		if _, err := c.Say(ctx, "x", "", false); err == nil || errors.Is(err, phone.ErrRefused) != final {
			t.Errorf("%d: %v", code, err)
		}
	}
	for code, shut := range map[int]bool{403: true, 401: true, 400: false, 500: false} {
		g.fail["sendMessage"] = fmt.Sprintf(`{"ok":false,"error_code":%d,"description":"no"}`, code)
		if _, err := c.Say(ctx, "x", "", false); errors.Is(err, phone.ErrShut) != shut {
			t.Errorf("%d: %v", code, err)
		}
	}
	if _, err := Kind("http://127.0.0.1:1").Open("SECRET", "7").Say(ctx, "x", "", false); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("error %v", err)
	}
}

func TestOnlyTheOneWhoOpensTheLinkIsPaired(t *testing.T) {
	g := start(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	g.fail["getUpdates"] = `{"ok":false,"error_code":409,"description":"someone else is listening"}` // the daemon, for a moment
	address, after, err := Kind(g.URL).Join(ctx, "T", func(link string) error {
		code, ok := strings.CutPrefix(link, "https://t.me/my_axon_bot?start=")
		if !ok || len(code) != 32 {
			t.Errorf("link %q", link)
		}
		g.add(1, `"message":{"message_id":1,"chat":{"id":8,"type":"private"},"text":"/start guess"}`)
		g.add(2, `"message":{"message_id":2,"chat":{"id":9,"type":"group"},"text":"/start `+code+`"}`)
		g.add(3, `"message":{"message_id":3,"chat":{"id":7,"type":"private"},"text":"/start `+code+`"}`)
		return nil
	})
	if address != "7" || after != 3 || err != nil {
		t.Fatal(address, after, err)
	}
}

// Nothing of a long answer is lost, whatever it is made of.
func TestALongMessageGoesOnInTheNext(t *testing.T) {
	g := start(t)
	c, ctx := Kind(g.URL).Open("T", "7"), context.Background()
	long := strings.TrimSpace(strings.Repeat("the cart is blue 🙂 now\n", 400))
	if _, err := c.Say(ctx, long, "5", true); err != nil {
		t.Fatal(err)
	}
	var said []string
	for i, call := range g.calls {
		var in struct {
			Text  string
			About any `json:"reply_parameters"`
			Ask   any `json:"reply_markup"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(call, "sendMessage ")), &in); err != nil {
			t.Fatal(err)
		}
		if n := len(utf16.Encode([]rune(in.Text))); n > 4096 {
			t.Errorf("message %d has %d, Telegram refuses it", i, n)
		}
		if first, last := i == 0, i == len(g.calls)-1; (in.About != nil) != first || (in.Ask != nil) != last {
			t.Errorf("message %d of %d: about %v, asks %v", i, len(g.calls), in.About, in.Ask)
		}
		said = append(said, in.Text)
	}
	if got := strings.Join(said, "\n"); got != long || len(said) < 2 {
		t.Fatalf("%d messages say something else", len(said))
	}
	for _, s := range []string{strings.Repeat("🙂", 3000), strings.Repeat("é", 5000)} { // no place to cut
		now, rest := split(s, mostText)
		if now+rest != s || !utf8.ValidString(now) || rest == "" {
			t.Error("cut wrong")
		}
	}
	g.calls = nil
	if _, err := c.Show(ctx, []byte("PNG!"), strings.Repeat("a word ", 200)+"end"); err != nil {
		t.Fatal(err)
	}
	if len(g.calls) != 2 || !strings.Contains(g.calls[1], `word end"`) {
		t.Fatal("the rest of a picture's words is lost")
	}
}
