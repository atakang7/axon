package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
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

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/datadir"
	"github.com/atakang7/axon/v2/internal/fresh"
	"github.com/atakang7/axon/v2/mobile"
)

func mobileCmd(args []string) error {
	fs := flag.NewFlagSet("mobile", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:19337", "address to serve Axon Mobile PWA on")
	hubDir := fs.String("hub-dir", filepath.Join(datadir.Config(), "hub"), "hub state directory")
	daemonURL := fs.String("daemon", os.Getenv("AXON_DAEMON_URL"), "the daemon to show (default: this machine's)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	h, err := hub.Open(*hubDir, "hub")
	if err != nil {
		return err
	}
	// Ensure Mobile itself is bootstrapped if this is a brand-new Hub.
	_, _ = h.BootstrapFirst(mobile.Manifest())

	machine, err := machineProxy(*daemonURL)
	if err != nil {
		return err
	}
	token, err := mobileToken()
	if err != nil {
		return err
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Handler: mobile.Handler(mobile.Options{
			Machine: machine,
			Hub:     h,
			// Authenticate every API call using a real Bearer token; NEVER trust
			// caller-supplied headers like X-Member.
			Caller: func(r *http.Request) (hub.Manifest, error) {
				if r.Header.Get("X-Member") != "" {
					return hub.Manifest{}, errors.New("forged X-Member header rejected")
				}
				got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
				if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
					return hub.Manifest{}, errors.New("unauthorized")
				}
				m, exists := h.Get(mobile.Manifest().Key())
				if !exists {
					return hub.Manifest{}, hub.ErrMemberNotFound
				}
				return m, nil
			},
		}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	// The phone asks again by itself, so Mobile is always free to restart.
	fresh.OnReplaced(func() bool { stop(); return true })
	fmt.Fprintf(os.Stderr, "axon mobile is open on http://%s\nlog in once with the key in %s, or open http://%s/#key=<key>\n", ln.Addr(), mobileKeyFile(), ln.Addr())
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}

// machineProxy passes requests on to the daemon, spoken with Mobile's own key.
func machineProxy(daemonURL string) (http.Handler, error) {
	base := strings.TrimSpace(daemonURL)
	if base == "" {
		base = trust.URL(client.LocalAddr())
	}
	to, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	return &httputil.ReverseProxy{
		Transport:     client.As(node.App, "mobile").Client(0).Transport,
		FlushInterval: -1,
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(to)
			// the phone's login stays here; the daemon knows Mobile by its key
			for _, h := range []string{"Authorization", "Cookie", "Origin", "Referer"} {
				r.Out.Header.Del(h)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			http.Error(w, "the machine is not reachable: "+err.Error(), http.StatusBadGateway)
		},
	}, nil
}

func mobileKeyFile() string { return filepath.Join(datadir.Config(), "mobile-key") }

// mobileToken is the key the phone logs in with: AXON_MOBILE_TOKEN, or one made
// on the first start and kept in a file only you can read. There is no way in
// without it, because any page open in a browser here can reach this address.
func mobileToken() (string, error) {
	if t := strings.TrimSpace(os.Getenv("AXON_MOBILE_TOKEN")); t != "" {
		return t, nil
	}
	if b, err := os.ReadFile(mobileKeyFile()); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return strings.TrimSpace(string(b)), nil
	}
	t := rand.Text()
	if err := os.MkdirAll(filepath.Dir(mobileKeyFile()), 0o700); err != nil {
		return "", err
	}
	return t, os.WriteFile(mobileKeyFile(), []byte(t+"\n"), 0o600)
}
