package tailscale

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/atakang7/axon/v2/daemon/node"
)

func TestIsTailnetIP(t *testing.T) {
	if !IsTailnetIP(net.ParseIP("100.117.47.78")) {
		t.Fatal("expected IPv4 tailnet IP to match")
	}
	if !IsTailnetIP(net.ParseIP("fd7a:115c:a1e0::1")) {
		t.Fatal("expected IPv6 tailnet IP to match")
	}
	if IsTailnetIP(net.ParseIP("192.168.1.5")) {
		t.Fatal("LAN IP must not match tailnet")
	}
}

func TestAuthWithWhoIs(t *testing.T) {
	auth := Auth{
		WhoIs: func(ctx context.Context, remoteAddr string) (string, error) {
			return "lab.tailnet.ts.net", nil
		},
	}
	req := httptest.NewRequest(http.MethodPost, "/exec", nil)
	req.RemoteAddr = "100.117.47.78:44321"
	id, err := auth.Authenticate(req)
	if err != nil || id.Subject != "lab.tailnet.ts.net" || id.Source != "tailscale" {
		t.Fatalf("got (%+v, %v)", id, err)
	}

	// Non-tailnet IP rejected even with WhoIs.
	req.RemoteAddr = "203.0.113.5:44321"
	if _, err := auth.Authenticate(req); !errors.Is(err, node.ErrUnauthorized) {
		t.Fatalf("non-tailnet err = %v, want ErrUnauthorized", err)
	}
}
