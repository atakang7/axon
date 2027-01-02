// Package mobile serves Axon Mobile, a page for your phone. It shows what this
// machine's daemon tells it and sends what you say; the daemon decides what
// Mobile may do.
package mobile

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/acp/piece"
)

//go:embed app.html
var appHTML []byte

//go:embed manifest.webmanifest
var webManifest []byte

//go:embed sw.js
var serviceWorkerJS []byte

// Main serves the page until it is told to stop.
func Main(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// The phone asks again by itself, so Mobile is always free to restart.
	piece.OnReplaced(func() bool { stop(); return true })
	return Run(ctx, args)
}

// Run serves the page until ctx ends.
func Run(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mobile", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:19337", "address to serve Axon Mobile PWA on")
	show := fs.String("daemon", os.Getenv("AXON_DAEMON_URL"), "the machine to show, by name or address (default: this one)")
	_ = fs.String("hub-dir", "", "no longer used: the daemon keeps the Hub")
	if err := fs.Parse(args); err != nil {
		return err
	}
	h, err := home.Open("mobile")
	if err != nil {
		return err
	}
	token, err := login()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: Handler(h, strings.TrimSuffix(strings.TrimPrefix(*show, "https://"), "/"), token), ReadHeaderTimeout: 10 * time.Second}
	defer context.AfterFunc(ctx, func() { _ = srv.Close() })()
	fmt.Fprintf(os.Stderr, "axon mobile is open on http://%s\nlog in once with the key in %s, or open http://%s/#key=<key>\n", ln.Addr(), KeyFile(), ln.Addr())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Handler is the page, and the parts of h it may reach with token, for the named
// machine or this one. Running commands and touching files are not among them.
func Handler(h *home.Home, show, token string) http.Handler {
	mux := http.NewServeMux()
	file := func(path, kind string, body []byte) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", kind)
			_, _ = w.Write(body)
		})
	}
	file("/{$}", "text/html; charset=utf-8", appHTML)
	file("/manifest.webmanifest", "application/manifest+json", webManifest)
	file("/sw.js", "application/javascript", serviceWorkerJS)

	to, err := url.Parse(h.URL)
	machine := &httputil.ReverseProxy{
		Transport:     h.HTTP.Transport,
		FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(to)
			// the phone's login stays here; the daemon knows Mobile by its key
			for _, name := range []string{"Authorization", "Cookie", "Origin", "Referer", home.MachineHeader} {
				r.Out.Header.Del(name)
			}
			if show != "" && show != to.Host {
				r.Out.Header.Set(home.MachineHeader, show)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			http.Error(w, "the machine is not reachable: "+err.Error(), http.StatusBadGateway)
		},
	}
	pass := func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if err != nil || token == "" || !ok || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			http.Error(w, "unauthorized", http.StatusForbidden)
			return
		}
		machine.ServeHTTP(w, r)
	}
	for _, path := range []string{home.ACPPath, home.QuestionsPath, home.AnswerPath, home.EventsPath, home.RulesPath, home.MembersPath, home.MembersPath + "/"} {
		mux.HandleFunc(path, pass)
	}
	return mux
}

// KeyFile holds what the phone logs in with.
func KeyFile() string { return filepath.Join(key.Config(), "mobile-key") }

// login is the key the phone logs in with: AXON_MOBILE_TOKEN, or one made on the
// first start and kept in a file only you can read. There is no way in without
// it, because any page open in a browser here can reach this address.
func login() (string, error) {
	if t := strings.TrimSpace(os.Getenv("AXON_MOBILE_TOKEN")); t != "" {
		return t, nil
	}
	if b, err := os.ReadFile(KeyFile()); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return strings.TrimSpace(string(b)), nil
	}
	t := rand.Text()
	if err := os.MkdirAll(filepath.Dir(KeyFile()), 0o700); err != nil {
		return "", err
	}
	return t, os.WriteFile(KeyFile(), []byte(t+"\n"), 0o600)
}
