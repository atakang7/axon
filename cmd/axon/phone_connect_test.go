package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/phone"
	"github.com/atakang7/axon/v2/plug/telegram"
)

type tgDesktop struct {
	desk.DesktopController
	mu     sync.Mutex
	clip   string
	opened chan string
}

func (d *tgDesktop) OpenTarget(s string) error { d.opened <- s; return nil }
func (d *tgDesktop) GetClipboard() (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.clip, nil
}
func (d *tgDesktop) SetClipboard(s string) error { d.mu.Lock(); d.clip = s; d.mu.Unlock(); return nil }

func TestConnectMyPhoneNeedsNoTerminal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("AppData", t.TempDir())
	was := clipboardEvery
	clipboardEvery = 5 * time.Millisecond
	defer func() { clipboardEvery = was }()
	tg := newChat(t)
	real := tg.Config.Handler
	var seen sync.Map
	tg.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Store(strings.Split(r.URL.Path, "/")[1], true)
		if strings.HasSuffix(r.URL.Path, "/getMe") {
			_, _ = w.Write([]byte(`{"ok":true,"result":{"username":"my_bot"}}`))
			return
		}
		real.ServeHTTP(w, r)
	})
	d := &tgDesktop{clip: "something of the user's", opened: make(chan string, 9)}
	said := make(chan string, 9)
	if line := askForKey(d, telegram.Kind("")); !strings.Contains(line, "Telegram is opening") || !strings.Contains(<-d.opened, "BotFather") {
		t.Fatal(line)
	}
	end := make(chan string, 1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() { end <- pairPhone(ctx, d, telegram.Kind(tg.URL), func(s string) { said <- s }) }()
	time.Sleep(30 * time.Millisecond)
	if got, _ := d.GetClipboard(); got != "something of the user's" {
		t.Fatalf("the clipboard was touched: %q", got)
	}

	const token = "123456789:AAbbCCddEEffGGhhIIjjKKllMMnnOOppQQr"
	_ = d.SetClipboard("Use this token to access the HTTP API:\n" + token + "\nKeep it secure") // the whole message is fine too
	link, err := url.Parse(<-d.opened)
	if err != nil || link.Path != "/my_bot" || !strings.Contains(<-said, "press Start") {
		t.Fatalf("opened %v %v", link, err)
	}
	if got, _ := d.GetClipboard(); got != "" {
		t.Errorf("the token stayed on the clipboard: %q", got)
	}
	if _, ok := seen.Load("bot" + token); !ok {
		t.Error("another token was used")
	}
	if phone.Connected(phoneFile()) {
		t.Error("connected before anyone pressed Start")
	}
	tg.say("/start "+link.Query().Get("start"), 0)
	if got := <-end; !strings.Contains(got, "is connected") || !phone.Connected(phoneFile()) {
		t.Fatalf("%q", got)
	}
}
