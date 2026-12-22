package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"net"
	"net/http"
	"sync/atomic"

	"github.com/atakang7/axon/v2/internal/node"
	"github.com/atakang7/axon/v2/internal/qr"
)

//go:embed phone_page.html
var phoneHTML []byte

// phonePage is /phone. At the computer it shows a code for the phone's camera;
// the phone that follows it lands in Axon.
type phonePage struct {
	own     func(context.Context) (node.Own, error)
	arrived atomic.Int64 // how many times a device came through the code
}

// phoneStep is what the user does next to have their phone here. Link is what
// the phone's camera should open.
func phoneStep(own node.Own, err error, port string) (s struct {
	Line    string `json:"line"`
	Page    string `json:"page,omitempty"` // to open on this computer
	Link    string `json:"link,omitempty"`
	Code    string `json:"code,omitempty"`
	Arrived int64  `json:"arrived"`
}) {
	if err != nil || !own.Ready {
		s.Line, s.Page = own.Next, own.Page
		return s
	}
	for _, d := range own.Devices {
		if d.Phone && len(own.IPs) > 0 {
			s.Line = "Point your phone's camera at the code. If nothing opens, turn on " + own.Name + " on the phone."
			s.Link = "http://" + net.JoinHostPort(own.IPs[0], port) + "/phone"
			return s
		}
	}
	s.Line = "Point your phone's camera at the code to get " + own.Name + ", and sign in there with the same account."
	s.Link = own.Get
	return s
}

func (p *phonePage) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(host); ip != nil && !ip.IsLoopback() {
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
	s := phoneStep(own, err, port)
	s.Arrived = p.arrived.Load()
	if s.Link != "" {
		s.Code, _ = qr.SVG(s.Link)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s)
}
