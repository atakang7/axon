package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/relay"
	"github.com/atakang7/axon/v2/internal/datadir"
	"github.com/atakang7/axon/v2/mobile"
)

func mobileCmd(args []string) error {
	fs := flag.NewFlagSet("mobile", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:19337", "address to serve Axon Mobile PWA on")
	hubDir := fs.String("hub-dir", filepath.Join(datadir.Config(), "hub"), "hub state directory")
	daemonURL := fs.String("daemon", strings.TrimSpace(os.Getenv("AXON_DAEMON_URL")), "daemon base URL to forward /v1/acp requests to")
	if err := fs.Parse(args); err != nil {
		return err
	}
	h, err := hub.Open(*hubDir, "hub")
	if err != nil {
		return err
	}
	// Ensure Mobile itself is bootstrapped if this is a brand-new Hub.
	_, _ = h.BootstrapFirst(mobile.Manifest())

	var cp control.ControlPlane
	if strings.TrimSpace(*daemonURL) != "" {
		cp = &control.HTTPClient{
			BaseURL: strings.TrimSpace(*daemonURL),
			HTTP:    client.As(node.App, "mobile").Client(10 * time.Second),
		}
	} else {
		cp = control.NewManager("local", nil)
	}
	rel := relay.NewServer(nil, nil)

	token := strings.TrimSpace(os.Getenv("AXON_MOBILE_TOKEN"))

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Handler: mobile.Handler(mobile.Options{
			Control: cp,
			Hub:     h,
			Relay:   rel,
			// Authenticate every API call using a real Bearer token; NEVER trust
			// caller-supplied headers like X-Member.
			Caller: func(r *http.Request) (hub.Manifest, error) {
				if r.Header.Get("X-Member") != "" {
					return hub.Manifest{}, errors.New("forged X-Member header rejected")
				}
				if token != "" {
					auth := r.Header.Get("Authorization")
					got, ok := strings.CutPrefix(auth, "Bearer ")
					if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
						return hub.Manifest{}, errors.New("unauthorized")
					}
				} else {
					host, _, _ := net.SplitHostPort(r.RemoteAddr)
					ip := net.ParseIP(host)
					if ip == nil || !ip.IsLoopback() {
						return hub.Manifest{}, errors.New("unauthorized remote caller")
					}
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
	fmt.Fprintf(os.Stderr, "axon mobile listening on http://%s\n", ln.Addr().String())
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return err
	}
	return nil
}
