package tailscale

import (
	"context"
	"errors"
	"net"

	"github.com/atakang7/axon/v2/internal/node"
)

// Network is Tailscale as the private line between the user's computers.
type Network struct {
	Auth
	Discovery
}

func (n Network) Has(ip net.IP) bool { return IsTailnetIP(ip) }

func (n Network) Own(ctx context.Context) (node.Own, error) {
	st, err := n.Status(ctx)
	switch {
	case errors.Is(err, ErrMissing):
		return node.Own{Next: "First this computer: install Tailscale and sign in. It is the private line between your computers.", Page: "https://tailscale.com/download"}, err
	case err != nil:
		return node.Own{Next: "Open Tailscale on this computer and sign in."}, err
	case !st.Running:
		return node.Own{Next: "Open Tailscale on this computer and sign in.", Page: st.SignIn}, nil
	}
	return node.Own{Name: "Tailscale", Get: "https://tailscale.com/download", Ready: true, IPs: st.IPs, Devices: st.Own, Next: "This computer is ready. On the other one, install Tailscale and sign in with the same account."}, nil
}
