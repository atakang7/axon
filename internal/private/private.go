// Package private is where the line between the user's own computers is
// chosen. Everything else in Axon only knows that there is one.
package private

import (
	"github.com/atakang7/axon/v2/internal/node"
	"github.com/atakang7/axon/v2/plug/tailscale"
)

var Net node.Network = tailscale.Network{Auth: tailscale.Auth{AllowTailnetIP: true}}
