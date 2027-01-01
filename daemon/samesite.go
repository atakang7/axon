package daemon

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// sameSite tells the user's own clients from a website open in their browser.
// This machine and the tailnet are trusted by address, and a browser shares
// that address with every page in it, so a page's requests are only taken from
// a page this daemon served.
func sameSite(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		u, err := url.Parse(o)
		if err != nil || !strings.EqualFold(u.Host, r.Host) {
			return false
		}
	}
	// A website can also point its own name at 127.0.0.1. Its pages then share
	// this daemon's origin, but still carry that name.
	from, _, _ := net.SplitHostPort(r.RemoteAddr)
	if ip := net.ParseIP(from); ip == nil || !ip.IsLoopback() {
		return true
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	return host == "localhost" || net.ParseIP(host) != nil ||
		!strings.Contains(host, ".") || strings.HasSuffix(host, ".ts.net")
}
