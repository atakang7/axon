package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/datadir"
)

func keyCmd(args []string) error {
	defaultDir := filepath.Join(datadir.Config(), "keys")
	if len(args) > 0 {
		switch args[0] {
		case "approve":
			fs := flag.NewFlagSet("key approve", flag.ContinueOnError)
			peersPath := fs.String("peers", filepath.Join(defaultDir, "peers.txt"), "approved peers file")
			if err := fs.Parse(args[1:]); err != nil {
				return err
			}
			if fs.NArg() < 2 {
				return fmt.Errorf("usage: axon key approve [-peers FILE] <name> <pubkey>")
			}
			pub, err := trust.ParsePublicKey(fs.Arg(1))
			if err != nil {
				return err
			}
			l, err := trust.NewList(*peersPath)
			if err != nil {
				return err
			}
			if err := l.Approve(fs.Arg(0), pub); err != nil {
				return err
			}
			fmt.Printf("approved %s\n", fs.Arg(0))
			return nil
		case "revoke":
			fs := flag.NewFlagSet("key revoke", flag.ContinueOnError)
			peersPath := fs.String("peers", filepath.Join(defaultDir, "peers.txt"), "approved peers file")
			if err := fs.Parse(args[1:]); err != nil {
				return err
			}
			if fs.NArg() < 1 {
				return fmt.Errorf("usage: axon key revoke [-peers FILE] <name-or-fingerprint>")
			}
			l, err := trust.NewList(*peersPath)
			if err != nil {
				return err
			}
			ok, err := l.Revoke(fs.Arg(0))
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("peer %q not found", fs.Arg(0))
			}
			fmt.Printf("revoked %s\n", fs.Arg(0))
			return nil
		}
	}
	fs := flag.NewFlagSet("key", flag.ContinueOnError)
	dir := fs.String("dir", defaultDir, "key directory")
	host, _ := os.Hostname()
	name := fs.String("name", host, "machine name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	id, err := trust.LoadOrCreate(*dir, *name)
	if err != nil {
		return err
	}
	fmt.Printf("%s %s %s\n", id.Name, id.PublicString(), id.Fingerprint())
	return nil
}
