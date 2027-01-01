//go:build !windows

package sandbox

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

// The room's only way out is this HTTP proxy, which runs outside it. It goes to
// the internet and nowhere near home: not to this machine, its network, other
// devices or a cloud's metadata address.

var errNotInternet = errors.New("sandbox: only the internet is open, not this machine or its network")

var shared = netip.MustParsePrefix("100.64.0.0/10") // carriers' own, and Tailscale's

// onInternet is asked about the address itself, after the name was looked up,
// so a name that points home does not help.
func onInternet(_, address string, _ syscall.RawConn) error {
	to, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := to.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || shared.Contains(ip) {
		return fmt.Errorf("%w: %s", errNotInternet, ip)
	}
	own, err := net.InterfaceAddrs()
	if err != nil {
		return err
	}
	for _, a := range own {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(net.IP(ip.AsSlice())) {
			return fmt.Errorf("%w: %s", errNotInternet, ip)
		}
	}
	return nil
}

// serveProxy answers on ln until ln is closed.
func serveProxy(ln net.Listener) *http.Server {
	dialer := &net.Dialer{Timeout: 20 * time.Second, Control: onInternet}
	refuse := func(w http.ResponseWriter, _ *http.Request, err error) {
		code := http.StatusBadGateway
		if errors.Is(err, errNotInternet) {
			code = http.StatusForbidden
		}
		http.Error(w, err.Error(), code)
	}
	plain := &httputil.ReverseProxy{
		Rewrite:       func(p *httputil.ProxyRequest) { p.Out.Host = p.In.Host },
		Transport:     &http.Transport{DialContext: dialer.DialContext, IdleConnTimeout: time.Minute},
		FlushInterval: -1,
		ErrorHandler:  refuse,
	}
	srv := &http.Server{ReadHeaderTimeout: 20 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			if r.URL.Host == "" {
				http.Error(w, "this is the sandbox's proxy", http.StatusBadRequest)
				return
			}
			plain.ServeHTTP(w, r)
			return
		}
		far, err := dialer.DialContext(r.Context(), "tcp", r.Host)
		if err != nil {
			refuse(w, r, err)
			return
		}
		defer far.Close()
		near, buffered, err := http.NewResponseController(w).Hijack()
		if err != nil {
			refuse(w, r, err)
			return
		}
		defer near.Close()
		if _, err := io.WriteString(near, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
			return
		}
		join(far, near, buffered)
	})}
	go func() { _ = srv.Serve(ln) }()
	return srv
}

// join passes bytes both ways until both sides are done. from holds what b
// already sent.
func join(a, b net.Conn, from io.Reader) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(a, from)
		finish(a)
	}()
	_, _ = io.Copy(b, a)
	finish(b)
	<-done
}

// finish says that nothing more comes.
func finish(c net.Conn) {
	if half, ok := c.(interface{ CloseWrite() error }); ok {
		_ = half.CloseWrite()
		return
	}
	_ = c.Close()
}

// proxyEnv sends the usual programs through the proxy at addr.
func proxyEnv(addr string) []string {
	env := []string{"NODE_USE_ENV_PROXY=1"}
	for _, name := range []string{"http_proxy", "https_proxy"} {
		env = append(env, name+"=http://"+addr, strings.ToUpper(name)+"=http://"+addr)
	}
	return append(env, "no_proxy=localhost,127.0.0.1,::1", "NO_PROXY=localhost,127.0.0.1,::1")
}
