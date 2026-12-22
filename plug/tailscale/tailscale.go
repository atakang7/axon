// Package tailscale is Axon's first-class native plug for Tailscale mesh
// authentication and peer discovery. It implements internal/node.Authenticator
// and internal/node.Discovery so remote compute nodes work seamlessly over a
// tailnet without baking Tailscale assumptions into core packages.
package tailscale

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/atakang7/axon/v2/internal/node"
	"github.com/atakang7/axon/v2/internal/proctree"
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

// Discovery implements node.Discovery by reading online peers from
// `tailscale status --json` (or an injected StatusJSON function in tests).
type Discovery struct {
	Port       int
	StatusJSON func(ctx context.Context) ([]byte, error)
}

func (d Discovery) Peers(ctx context.Context) ([]string, error) {
	port := d.Port
	if port <= 0 {
		port = 19336
	}
	fetch := d.StatusJSON
	if fetch == nil {
		fetch = defaultStatusJSON
	}
	raw, err := fetch(ctx)
	if err != nil {
		return nil, err
	}
	var st struct {
		Peer map[string]struct {
			TailscaleIPs []string `json:"TailscaleIPs"`
			Online       bool     `json:"Online"`
		} `json:"Peer"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("tailscale status: %w", err)
	}
	var addrs []string
	portStr := strconv.Itoa(port)
	for _, p := range st.Peer {
		if !p.Online || len(p.TailscaleIPs) == 0 {
			continue
		}
		addrs = append(addrs, net.JoinHostPort(p.TailscaleIPs[0], portStr))
	}
	return addrs, nil
}

// ErrMissing means that Tailscale isn't on this computer.
var ErrMissing = errors.New("tailscale is not installed")

// Status is how far this computer is, and the user's other devices.
type Status struct {
	Running bool
	SignIn  string   // the page to sign in on, when Tailscale offers one
	IPs     []string // this computer's
	Own     []node.Device
	Host    string // the name it has certificates for, if HTTPS is on
}

// Status asks Tailscale. The devices are those signed in as the same user as
// this one. Tagged devices belong to nobody, and shared ones to somebody else.
func (d Discovery) Status(ctx context.Context) (Status, error) {
	fetch := d.StatusJSON
	if fetch == nil {
		fetch = defaultStatusJSON
	}
	raw, err := fetch(ctx)
	if err != nil {
		return Status{}, err
	}
	type device struct {
		HostName, OS string
		Online       bool
		UserID       int64
		TailscaleIPs []string
		Tags         []string
		ShareeNode   bool
	}
	var st struct {
		BackendState string
		AuthURL      string
		Self         device
		CertDomains  []string
		Peer         map[string]device
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		return Status{}, fmt.Errorf("tailscale status: %w", err)
	}
	out := Status{Running: st.BackendState == "Running", SignIn: st.AuthURL, IPs: st.Self.TailscaleIPs}
	if len(st.CertDomains) > 0 {
		out.Host = st.CertDomains[0]
	}
	if st.Self.UserID == 0 || len(st.Self.Tags) > 0 {
		return out, nil // this device is nobody's
	}
	for _, p := range st.Peer {
		if p.UserID == st.Self.UserID && len(p.Tags) == 0 && !p.ShareeNode {
			out.Own = append(out.Own, node.Device{Name: p.HostName, Phone: p.OS == "iOS" || p.OS == "android", Online: p.Online, IPs: p.TailscaleIPs})
		}
	}
	return out, nil
}

func defaultStatusJSON(ctx context.Context) ([]byte, error) {
	exe, err := command()
	if err != nil {
		return nil, err
	}
	out, err := proctree.Command(ctx, exe, "status", "--json").Output()
	if len(out) > 0 { // signed out, it answers and fails
		return out, nil
	}
	return out, err
}

func command() (string, error) {
	exe, err := exec.LookPath("tailscale")
	if err != nil && runtime.GOOS == "darwin" { // the App Store's version has no command
		exe, err = "/Applications/Tailscale.app/Contents/MacOS/Tailscale", nil
		if _, serr := os.Stat(exe); serr != nil {
			err = serr
		}
	}
	if err != nil && runtime.GOOS == "windows" { // installed just now: our PATH is older
		exe = filepath.Join(os.Getenv("ProgramFiles"), "Tailscale", "tailscale.exe")
		_, err = os.Stat(exe)
	}
	if err != nil {
		return "", ErrMissing
	}
	return exe, nil
}
