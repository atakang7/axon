package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	axon "github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/daemon"
	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/phone"
	"github.com/atakang7/axon/v2/internal/private"
	"github.com/atakang7/axon/v2/internal/site"
	"github.com/atakang7/axon/v2/internal/stream"
	"github.com/atakang7/axon/v2/internal/together"
	"github.com/atakang7/axon/v2/internal/voice"
)

// This file plugs the changed site and the phone into the daemon's feedback.

// previewSites reaches a preview on another machine through that machine's own
// daemon, because dev servers mostly listen to their own machine only.
func previewSites(d *daemon.Daemon, mgr *control.Manager, router *feedback.Router, listen string) *site.Sites {
	host, _, _ := net.SplitHostPort(listen) // reachable from where the daemon is
	if host == "" {
		host = "0.0.0.0"
	}
	return &site.Sites{
		Say: router.Say, Allow: d.Trusted, Host: host,
		Find: func(ctx context.Context, machine string, port int) (site.Upstream, error) {
			if machine == "" || strings.EqualFold(machine, mgr.Machine()) {
				u, err := url.Parse("http://localhost:" + strconv.Itoa(port))
				return site.Upstream{URL: u}, err
			}
			cli, ok := mgr.ResolvePeerClient(ctx, machine)
			if !ok {
				return site.Upstream{}, fmt.Errorf("%s is not reachable", machine)
			}
			u, err := url.Parse(strings.TrimRight(cli.BaseURL, "/") + "/v1/proxy/local/" + strconv.Itoa(port))
			return site.Upstream{URL: u, Token: cli.Token}, err
		},
	}
}

// knownChat is what Axon knows, with the chat an Axon before the stream was
// connected to.
func knownChat() *stream.Stream {
	k := known()
	phone.Bring(k, filepath.Join(daemon.StateDir(), "phone.json"))
	return k
}

// telegramURL is empty for Telegram's own servers, or the address of a Bot API
// server the user runs.
func telegramURL() string { return strings.TrimRight(axon.String("AXON_TELEGRAM_URL"), "/") }

func newPhone(ctx context.Context, mgr *control.Manager, router *feedback.Router, g *together.Group, places *atomic.Int32, user hands, there reach) *phone.Phone {
	hub := &voiceHub{reach: there.do}
	var elsewhere atomic.Bool // the user's own computer is off, and this one answers for it
	var homeName atomic.Value
	p := &phone.Phone{
		Feedback: remoteNews{feedback.Local{Router: router}, places},
		Name:     mgr.Machine(),
		Known:    knownChat(),
		Pictures: filepath.Join(daemon.StateDir(), "phone"),
		Kinds:    phoneKinds(),
		Shut: func() int64 {
			return router.Remind("Nothing I write reaches your phone chat any more. Unblock it and write me one word there, or connect it again. Until then I keep what I have for it", time.Now(), nil, nil).ID
		},
		// With nothing at the computer to tell the news, waiting for the
		// computer to go first would only make it late.
		Away: user.away,
		Link: phoneLink,
		Picture: func(ctx context.Context, n feedback.News) []byte {
			return loadPicture(ctx, mgr, n)
		},
	}
	if g != nil {
		p.Feedback = remoteNews{feedback.Local{Router: router, From: func() time.Time { return g.LastDone(jobPhone) }}, places}
		p.Mine = func(home string) bool {
			if !g.Mine(jobPhone, home) {
				return false
			}
			elsewhere.Store(home != "" && !strings.EqualFold(home, mgr.Machine()))
			homeName.Store(home)
			return true
		}
	}
	var held *patient
	think := func(ctx context.Context, text string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		brain, _ := hub.ensureBrain(nil)
		hub.deskTools.Send = p.Send
		brain.Where = "They are writing from their phone, or another place that is not this computer. They may not see or hear this computer: put what they want to know in your answer, and open or play things on the computer only if they ask for that. Leave out vocal cues."
		if elsewhere.Load() {
			brain.Where += fmt.Sprintf(" Their computer %s is off or asleep, so you answer from %s. You cannot reach the screen, sound, apps, browser or files of %[1]s, and its projects cannot be worked on until it is back: say so when it matters.", homeName.Load(), mgr.Machine())
		}
		// "Carry on with that page" means the one they left open.
		hub.see(user.last(ctx))
		res, err := brain.HandleStream(ctx, text, func(string) {}, func(string) { held.begin() })
		if err != nil {
			fmt.Fprintln(os.Stderr, "axon env: phone:", err)
			if len(res.ToolsUsed) > 0 {
				return "", &halfDone{err}
			}
			return "", err
		}
		return voice.Written(res.Spoken), nil
	}
	p.Hear = func(ctx context.Context, ogg []byte) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return transcribe(ctx, ogg)
	}
	held = newPatient(ctx, filepath.Join(daemon.StateDir(), "asked.json"), think, p.Hear, func(line string, told func()) {
		router.Remind(line, time.Now(), told, nil)
	})
	p.Got, p.Keep, router.Held = held.Got, held.KeepNote, held
	p.Ask = func(ctx context.Context, text string) (string, error) {
		if openRouterKey() == "" { // replies still work: they need no model
			return "", errors.New("I can only pass on what you say about a result right now: answer on the result itself. For anything else run axon setup on " + mgr.Machine() + ".")
		}
		return held.Ask(ctx, text)
	}
	return p
}

// whyNot is why Axon has no answer, in words that say what to do about it.
func whyNot(err error) string {
	var half *halfDone
	if errors.As(err, &half) {
		return "I was cut off partway, so some of it may be done and some not. Ask me what is under way."
	}
	var he *httpStatusErr
	if errors.As(err, &he) {
		switch he.code {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "OpenRouter doesn't accept my key any more, so I can't think. Run axon setup on your computer to give me a new one. Nothing was done."
		case http.StatusPaymentRequired:
			return "Your OpenRouter credit has run out, so I can't think. Nothing was done."
		case http.StatusTooManyRequests:
			if he.after >= time.Minute {
				return fmt.Sprintf("I've reached OpenRouter's limit. It opens again in %d minutes. Nothing was done.", int(he.after.Minutes()+0.99))
			}
			return "OpenRouter is asking me to slow down. Nothing was done; try again in a minute."
		}
	}
	return "I can't reach my model right now. Nothing was done; try again in a minute."
}

// phoneLink is where the phone opens a result: over the private network, which
// needs the private network on both ends.
func phoneLink(n feedback.News) string {
	if n.URL == "" {
		return ""
	}
	host := ""
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && private.Net.Has(ipn.IP) {
			host = ipn.IP.String()
		}
	}
	u := site.At(n.URL, host)
	if host == "" && site.IsLocal(u) {
		return "" // it would open nothing there
	}
	return u
}

func loadPicture(ctx context.Context, mgr *control.Manager, n feedback.News) []byte {
	const most = 10 << 20 // more than a chat takes as a picture
	cli, ok := mgr.ResolvePeerClient(ctx, n.Machine)
	if !ok {
		if st, err := os.Stat(n.Picture); err != nil || st.Size() > most {
			return nil
		}
		b, _ := os.ReadFile(n.Picture)
		return b
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(cli.BaseURL, "/")+"/v1/artifact?path="+url.QueryEscape(n.Picture), nil)
	if err != nil {
		return nil
	}
	if cli.Token != "" {
		req.Header.Set("Authorization", "Bearer "+cli.Token)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, most+1))
	if err != nil || res.StatusCode != http.StatusOK || len(b) > most {
		return nil
	}
	return b
}

// phoneCmd connects the user's phone to this machine, once.
func phoneCmd(args []string) error {
	if len(args) == 1 && args[0] == "off" {
		if err := phone.Disconnect(knownChat()); err != nil {
			return err
		}
		fmt.Println("Your phone is disconnected.")
		return nil
	}
	if len(args) > 0 {
		return errors.New("usage: axon env phone [off]")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var d desk.DesktopController
	if desk.HasDesktop() {
		d = desk.NewPlatformDesktop()
	}
	k := phoneKinds()[0]
	fmt.Println(askForKey(d, k))
	fmt.Print("Copy the token it gives you, or paste it here: ")
	typed := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		typed <- strings.TrimSpace(line)
	}()
	key, err := takeKey(ctx, d, k, typed)
	if err != nil {
		return err
	}
	if err := phone.Connect(ctx, k, key, knownChat(), func(link string) {
		fmt.Println("\nNow " + k.Last + " in " + k.Name + ", here or on your phone:\n\n  " + link + "\n")
		if d != nil {
			_ = d.OpenTarget(link)
		}
	}); err != nil {
		return err
	}
	fmt.Println("Connected. Axon will tell you there when something is done and you are not at this computer.")
	return nil
}
