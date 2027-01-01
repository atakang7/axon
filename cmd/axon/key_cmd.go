package main

import (
	"flag"
	"fmt"
	"strings"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/trust"
)

// keyCmd is `axon key`: this machine's key, the machines you approved, and the
// ones that knocked and wait for your yes.
//
//	axon key                                 who is in, who waits
//	axon key approve <name or key>           let a waiting machine in
//	axon key approve <name> <public key>     let one in that never knocked
//	axon key revoke <name or key>            take a machine back, with its apps and agents
func keyCmd(args []string) error {
	verb := ""
	if len(args) > 0 && (args[0] == "approve" || args[0] == "revoke") {
		verb, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("key", flag.ContinueOnError)
	dir := fs.String("dir", key.Dir(), "key folder")
	if err := fs.Parse(args); err != nil {
		return err
	}
	keys, err := trust.Open(*dir, home.MachineName())
	if err != nil {
		return err
	}
	switch verb {
	case "approve":
		p, err := keys.Approve(fs.Arg(0), fs.Arg(1))
		if err != nil {
			return err
		}
		fmt.Printf("approved %s (%s)\n", p.Name, p.Fingerprint)
	case "revoke":
		ok, err := keys.Peers.Revoke(fs.Arg(0))
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("no approved machine is called %q", fs.Arg(0))
		}
		fmt.Printf("revoked %s\n", fs.Arg(0))
	default:
		if fs.NArg() > 0 {
			return fmt.Errorf("axon key: unexpected %q; use approve or revoke", fs.Arg(0))
		}
		fmt.Printf("this machine  %s  %s  %s\n", keys.Self.Name, keys.Self.Fingerprint(), strings.TrimSpace(keys.Self.PublicString()))
		for _, p := range keys.Peers.All() {
			fmt.Printf("approved      %s  %s\n", p.Name, p.Fingerprint)
		}
		for _, w := range keys.Waiting.All() {
			fmt.Printf("waiting       %s  %s  from %s: axon key approve %s\n", w.Name, key.FingerprintOf(w.Pub()), w.Addr, w.Name)
		}
	}
	return nil
}
