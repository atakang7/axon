// Package tailscale says who is calling over the user's tailnet. It fills the
// daemon's Authenticator.
package tailscale

import (
	"context"
	"net"
	"net/http"

	"github.com/atakang7/axon/v2/daemon/node"
)

var (
	tailnetV4 = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}
	tailnetV6 = &net.IPNet{IP: net.ParseIP("fd7a:115c:a1e0::"), Mask: net.CIDRMask(48, 128)}
)

// IsTailnetIP reports whether ip falls within Tailscale's IPv4 (100.64.0.0/10)
// or IPv6 (fd7a:115c:a1e0::/48) address ranges.
func IsTailnetIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	return tailnetV4.Contains(ip) || tailnetV6.Contains(ip)
}

// WhoIsFunc verifies a remoteAddr against the local tailscaled daemon and
// returns the authenticated peer identity (e.g. "alice@example.com" or node
// DNS name). Returning an error rejects the caller.
type WhoIsFunc func(ctx context.Context, remoteAddr string) (string, error)

// Auth implements node.Authenticator for Tailscale peers.
//
// When WhoIs is set, every tailnet caller is cryptographically verified via
// tailscaled's identity lookup. When WhoIs is nil and AllowTailnetIP is true,
// callers from Tailscale's IP range are accepted directly (personal-tailnet
// compatibility mode).
type Auth struct {
	WhoIs          WhoIsFunc
	AllowTailnetIP bool
}

func (a Auth) Authenticate(r *http.Request) (node.PeerIdentity, error) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return node.PeerIdentity{}, node.ErrUnauthorized
	}
	ip := net.ParseIP(host)
	if !IsTailnetIP(ip) {
		return node.PeerIdentity{}, node.ErrUnauthorized
	}
	if a.WhoIs != nil {
		subject, err := a.WhoIs(r.Context(), r.RemoteAddr)
		if err != nil || subject == "" {
			return node.PeerIdentity{}, node.ErrUnauthorized
		}
		return node.PeerIdentity{Subject: subject, Source: "tailscale", Addr: host}, nil
	}
	if a.AllowTailnetIP {
		return node.PeerIdentity{Subject: host, Source: "tailscale-ip", Addr: host}, nil
	}
	return node.PeerIdentity{}, node.ErrUnauthorized
}
