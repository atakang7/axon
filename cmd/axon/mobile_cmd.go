package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/relay"
	"github.com/atakang7/axon/v2/internal/datadir"
	"github.com/atakang7/axon/v2/mobile"
)

func mobileCmd(args []string) error {
	fs := flag.NewFlagSet("mobile", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:19337", "address to serve Axon Mobile PWA on")
	hubDir := fs.String("hub-dir", filepath.Join(datadir.Config(), "hub"), "hub state directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	h, err := hub.Open(*hubDir, "hub")
	if err != nil {
		return err
	}
	// Ensure Mobile itself is bootstrapped if this is a brand-new Hub.
	_, _ = h.BootstrapFirst(mobile.Manifest())
	mgr := control.NewManager("local", nil)
	rel := relay.NewServer(nil, nil)

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := &http.Server{
		Handler: mobile.Handler(mobile.Options{
			Control: mgr,
			Hub:     h,
			Relay:   rel,
			Caller: func(r *http.Request) (hub.Manifest, error) {
				key := r.Header.Get("X-Member")
				if key == "" {
					key = mobile.Manifest().Key()
				}
				m, ok := h.Get(key)
				if !ok {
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
