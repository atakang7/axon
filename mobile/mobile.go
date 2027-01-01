// Package mobile serves Axon Mobile: a zero-bloat, cross-platform mobile PWA
// (Android & iOS) that is one more window with manifest can: [read, send,
// approve, settings], speaking ACP directly to the daemon and Hub.
package mobile

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/policy"
	"github.com/atakang7/axon/v2/daemon/relay"
)

//go:embed app.html
var appHTML []byte

//go:embed manifest.webmanifest
var webManifest []byte

//go:embed sw.js
var serviceWorkerJS []byte

// Manifest returns Axon Mobile's declared manifest: full control (read, send,
// approve, settings).
func Manifest() hub.Manifest {
	return hub.Manifest{
		Kind: hub.KindApp,
		Name: "mobile",
		Can:  []string{"read", "send", "approve", "settings"},
	}
}

// Options wires Axon Mobile to the daemon's ACP control plane, Hub, and Relay.
type Options struct {
	Control  control.ControlPlane
	Hub      *hub.Hub
	Relay    *relay.Server
	// Caller returns the authenticated member manifest for the current request
	// (defaults to Manifest() when nil, for local tests).
	Caller func(r *http.Request) (hub.Manifest, error)
}

// Handler serves the Axon Mobile PWA and mounts the ACP, Relay, and Hub member
// endpoints behind manifest-capability checks.
func Handler(opts Options) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(appHTML)
	})
	mux.HandleFunc("GET /manifest.webmanifest", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json")
		_, _ = w.Write(webManifest)
	})
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = w.Write(serviceWorkerJS)
	})

	callerOf := func(r *http.Request) (hub.Manifest, error) {
		if opts.Caller != nil {
			return opts.Caller(r)
		}
		return Manifest(), nil
	}

	if opts.Control != nil {
		cpHandler := control.Handler(opts.Control)
		mux.HandleFunc(control.ACPPath, func(w http.ResponseWriter, r *http.Request) {
			m, err := callerOf(r)
			if err != nil {
				http.Error(w, "unauthorized", http.StatusForbidden)
				return
			}
			capNeeded := "read"
			if r.Method == http.MethodPost {
				capNeeded = "send"
			}
			if err := policy.CheckAppAction(m, capNeeded); err != nil {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			cpHandler.ServeHTTP(w, r)
		})
	}

	if opts.Relay != nil {
		rHandler := opts.Relay.Handler()
		mux.HandleFunc("/v1/relay/", func(w http.ResponseWriter, r *http.Request) {
			m, err := callerOf(r)
			if err != nil {
				http.Error(w, "unauthorized", http.StatusForbidden)
				return
			}
			capNeeded := "read"
			if strings.HasSuffix(r.URL.Path, "/answer") {
				capNeeded = "approve"
			} else if r.Method == http.MethodPost {
				capNeeded = "send"
			}
			if err := policy.CheckAppAction(m, capNeeded); err != nil {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
			rHandler.ServeHTTP(w, r)
		})
	}

	if opts.Hub != nil {
		mux.HandleFunc("GET /v1/hub/members", func(w http.ResponseWriter, r *http.Request) {
			m, err := callerOf(r)
			if err != nil || policy.CheckAppAction(m, "read") != nil {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(opts.Hub.Members())
		})
		mux.HandleFunc("DELETE /v1/hub/members/{key}", func(w http.ResponseWriter, r *http.Request) {
			m, err := callerOf(r)
			if err != nil || policy.CheckAppAction(m, "settings") != nil {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			if err := opts.Hub.Revoke(m.Key(), r.PathValue("key")); err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}

	return mux
}
