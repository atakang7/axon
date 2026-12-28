package env

import (
	"errors"
	"net"
	"net/http"
	"net/netip"
)

// allow is the daemon's one refusal: callers that are not the owner. It lets
// in this machine and the owner's own devices, and says why it refuses.
func (d *Daemon) allow(r *http.Request) error {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return errors.New("caller has no address")
	}
	// The daemon serves programs, not web pages. A page open in the owner's
	// browser runs on the owner's device, so it must be refused by what it is.
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		return errors.New("web pages may not call the daemon")
	}
	addr := ap.Addr().Unmap()
	if !addr.IsLoopback() {
		return d.Net.Owns(r.Context(), addr)
	}
	// A proxy on this machine makes strangers look local, and a rebound DNS
	// name makes a web page look local.
	if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" {
		return errors.New("forwarded calls are not accepted")
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip, err := netip.ParseAddr(host); host != "localhost" && (err != nil || !ip.IsLoopback()) {
		return errors.New("local calls must be made to localhost")
	}
	return nil
}

func (d *Daemon) guard(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := d.allow(r); err != nil {
			http.Error(w, "refused: "+err.Error(), http.StatusForbidden)
			return
		}
		h(w, r)
	}
}
