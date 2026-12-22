package tailscale

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/node"
	"github.com/atakang7/axon/v2/internal/proctree"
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
	return node.Own{
		Host: st.Host, TurnOn: "press Enable HTTPS at the bottom of Tailscale's page", On: "https://login.tailscale.com/admin/dns",
		Name: "Tailscale", Get: "https://tailscale.com/download", Ready: true, IPs: st.IPs, Devices: st.Own,
		Next: "This computer is ready. On the other one, install Tailscale and sign in with the same account.",
	}, nil
}

// securePort is one nothing else is likely to serve on: the user's own
// addresses on Tailscale stay as they are.
const securePort = "19443"

// Secure asks Tailscale to serve the port, only to the user's own network.
// Tailscale keeps doing so until told otherwise.
func (n Network) Secure(ctx context.Context, port string) (string, error) {
	st, err := n.Status(ctx)
	if err != nil {
		return "", err
	}
	if st.Host == "" {
		return "", errors.New("HTTPS is off for this Tailscale network")
	}
	exe, err := command()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := proctree.Command(ctx, exe, "serve", "--bg", "--https="+securePort, "http://127.0.0.1:"+port).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("tailscale serve: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return "https://" + st.Host + ":" + securePort, nil
}
