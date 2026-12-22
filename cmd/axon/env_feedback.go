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
	"time"

	axon "github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/phone"
	"github.com/atakang7/axon/v2/internal/site"
	"github.com/atakang7/axon/v2/internal/voice"
	"github.com/atakang7/axon/v2/plug/tailscale"
)

// This file plugs the changed site and the phone into the daemon's feedback.

// previewSites reaches a preview on another machine through that machine's own
// daemon, because dev servers mostly listen to their own machine only.
func previewSites(d *axon.EnvDaemon, mgr *control.Manager, router *feedback.Router, listen string) *site.Sites {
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

func phoneFile() string { return filepath.Join(envStateDir(), "phone.json") }

// telegramURL is empty for Telegram's own servers, or the address of a Bot API
// server the user runs.
func telegramURL() string { return strings.TrimRight(axon.String("AXON_TELEGRAM_URL"), "/") }

func newPhone(mgr *control.Manager, router *feedback.Router) *phone.Phone {
	hub := &voiceHub{key: openRouterKey()}
	p := &phone.Phone{
		Feedback: feedback.Local{Router: router},
		File:     phoneFile(),
		Pictures: filepath.Join(envStateDir(), "phone"),
		Base:     telegramURL(),
		// With nothing at the computer to tell the news, waiting for the
		// computer to go first would only make it late.
		Away: func() bool { return router.Listeners() <= 1 || !userDesktop{}.Present() },
		Link: phoneLink,
		Picture: func(ctx context.Context, n feedback.News) []byte {
			return loadPicture(ctx, mgr, n)
		},
		Told: func(line string) { hub.memory().Record(time.Now(), "Axon Voice", line) },
	}
	if hub.key == "" {
		return p // replies still work: they need no model
	}
	p.Ask = func(ctx context.Context, text string) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		brain, _, _ := hub.ensureBrain(nil)
		hub.deskTools.Send = p.Send
		brain.Where = "They are writing from their phone. They may not see or hear this computer: put what they want to know in your answer, and open or play things on the computer only if they ask for that. Leave out vocal cues."
		res, err := brain.HandleStream(ctx, text, func(string) {}, func(string) {})
		if err != nil {
			fmt.Fprintln(os.Stderr, "axon env: phone:", err)
			return "", errors.New(whyNot(err))
		}
		return voice.Written(res.Spoken), nil
	}
	p.Hear = func(ctx context.Context, ogg []byte) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		return transcribeFile(ctx, hub.key, "clip.ogg", ogg)
	}
	return p
}

// whyNot is why Axon has no answer, in words that say what to do about it.
func whyNot(err error) string {
	var he *httpStatusErr
	if errors.As(err, &he) {
		switch he.code {
		case http.StatusUnauthorized, http.StatusForbidden:
			return "OpenRouter doesn't accept my key any more, so I can't think. It needs a new one on your computer. Nothing was done."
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
// needs Tailscale on both ends.
func phoneLink(n feedback.News) string {
	if n.URL == "" {
		return ""
	}
	host := ""
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if ipn, ok := a.(*net.IPNet); ok && ipn.IP.To4() != nil && tailscale.IsTailnetIP(ipn.IP) {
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
	const most = 10 << 20 // Telegram's limit for photos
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

// phoneCmd connects the user's Telegram to this machine, once.
func phoneCmd(args []string) error {
	if len(args) == 1 && args[0] == "off" {
		if err := os.Remove(phoneFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Println("Your phone is disconnected.")
		return nil
	}
	if len(args) > 0 {
		return errors.New("usage: axon env phone [off]")
	}
	fmt.Print("In Telegram, open @BotFather, send /newbot and pick any name.\nPaste the token it gives you here: ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	token := strings.TrimSpace(line)
	if token == "" {
		return errors.New("no token given")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := phone.Pair(ctx, phone.Bot{Token: token, Base: telegramURL()}, phoneFile(), func(link string) {
		fmt.Println("\nNow open this on your phone and press Start:\n\n  " + link + "\n")
	}); err != nil {
		return err
	}
	fmt.Println("Connected. Axon will tell you there when something is done and you are not at this computer.")
	return nil
}
