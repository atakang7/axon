package main

import (
	"context"
	"embed"
	"encoding/json"
	"net"
	"net/http"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/node"
	"github.com/atakang7/axon/v2/internal/push"
	"github.com/atakang7/axon/v2/internal/qr"
	"github.com/atakang7/axon/v2/internal/stream"
)

//go:embed phone_page.html
var phoneHTML []byte

// phoneApp is what makes the board an app on a phone's home screen.
//
//go:embed phone_app
var phoneApp embed.FS

// phonePage is /phone. At the computer it shows a code for the phone's camera;
// the phone that follows it lands in Axon.
type phonePage struct {
	own     func(context.Context) (node.Own, error)
	arrived atomic.Int64 // how many times a device came through the code
	phones  *push.Devices
	added   chan struct{} // a phone wants to be called

	secure func(ctx context.Context, port string) (string, error)
	mu     sync.Mutex
	at     string    // our https address, once there is one
	asked  time.Time // when we last tried to get one
}

func newPhonePage(own func(context.Context) (node.Own, error), secure func(context.Context, string) (string, error), self, file string, known *stream.Stream) *phonePage {
	return &phonePage{own: own, secure: secure, phones: &push.Devices{Self: self, File: file, Known: known}, added: make(chan struct{}, 1)}
}

// secureAt is our https address, or empty when there is none.
func (p *phonePage) secureAt(ctx context.Context, own node.Own, port string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if own.Host == "" || p.secure == nil {
		return ""
	}
	if p.at == "" && time.Since(p.asked) > 30*time.Second {
		p.at, _ = p.secure(context.WithoutCancel(ctx), port)
		p.asked = time.Now()
	}
	return p.at
}

// phoneStep is what the user does next to have their phone here. Link is what
// the phone's camera should open.
func phoneStep(own node.Own, err error, port, secure string) (s struct {
	Line    string `json:"line"`
	Page    string `json:"page,omitempty"` // to open on this computer
	Link    string `json:"link,omitempty"`
	Code    string `json:"code,omitempty"`
	Arrived int64  `json:"arrived"`
	// More is one more thing worth doing, and where.
	More   string `json:"more,omitempty"`
	MoreAt string `json:"more_at,omitempty"`
}) {
	if err != nil || !own.Ready {
		s.Line, s.Page = own.Next, own.Page
		return s
	}
	for _, d := range own.Devices {
		if d.Phone && len(own.IPs) > 0 {
			s.Line = "Point your phone's camera at the code. If nothing opens, turn on " + own.Name + " on the phone."
			s.Link = "http://" + net.JoinHostPort(own.IPs[0], port) + "/phone"
			switch {
			case secure != "":
				s.Link = secure + "/phone"
			case own.Host == "" && own.TurnOn != "":
				s.More, s.MoreAt = "To be told when something is done while the page is closed, "+own.TurnOn+" first.", own.On
			}
			return s
		}
	}
	s.Line = "Point your phone's camera at the code to get " + own.Name + ", and sign in there with the same account."
	s.Link = own.Get
	return s
}

// addressOnNetwork is where the user's other devices reach this machine, "" if
// they can't.
func addressOnNetwork(ctx context.Context, network func(context.Context) (node.Own, error), listen string) string {
	own, err := network(ctx)
	_, port, bad := net.SplitHostPort(listen)
	if err != nil || bad != nil || !own.Ready || len(own.IPs) == 0 {
		return ""
	}
	return "http://" + net.JoinHostPort(own.IPs[0], port)
}

func (p *phonePage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method + " " + r.URL.Path {
	case "GET /phone", "GET /phone/state":
	case "GET /phone/key":
		key, err := p.phones.Key()
		if err != nil {
			http.Error(w, "Axon can't call phones: "+err.Error(), http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(key))
		return
	case "POST /phone/call":
		var dev push.Device
		err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 10<<10)).Decode(&dev)
		if err == nil {
			err = p.phones.Add(dev)
		}
		if err != nil {
			http.Error(w, "Axon can't call this phone: "+err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case p.added <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
		return
	default:
		name := path.Base(r.URL.Path)
		raw, err := phoneApp.ReadFile("phone_app/" + name)
		if err != nil || r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		types := map[string]string{".js": "text/javascript", ".png": "image/png", ".webmanifest": "application/manifest+json"}
		w.Header().Set("Content-Type", types[path.Ext(name)])
		_, _ = w.Write(raw)
		return
	}
	if !fromHere(r) {
		p.arrived.Add(1)
		http.Redirect(w, r, "/board", http.StatusSeeOther)
		return
	}
	if r.URL.Path == "/phone" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(phoneHTML)
		return
	}
	own, err := p.own(r.Context())
	_, port, _ := net.SplitHostPort(r.Host)
	s := phoneStep(own, err, port, p.secureAt(r.Context(), own, port))
	s.Arrived = p.arrived.Load()
	if s.Link != "" {
		s.Code, _ = qr.SVG(s.Link)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s)
}

// fromHere reports whether the browser runs on this computer. What arrives over
// our https address comes from here too, but says for whom.
func fromHere(r *http.Request) bool {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip != nil && !ip.IsLoopback() {
		return false
	}
	first, _, _ := strings.Cut(r.Header.Get("X-Forwarded-For"), ",")
	ip := net.ParseIP(strings.TrimSpace(first))
	return ip == nil || ip.IsLoopback()
}
