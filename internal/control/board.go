package control

import _ "embed"

// boardHTML is Control Center: one page with no dependencies, served by any
// daemon at /board, on a desktop or on a phone over Tailscale.
//
//go:embed board.html
var boardHTML string
