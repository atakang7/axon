package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/internal/datadir"
)

func hubCmd(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: axon hub <bootstrap|join|revoke|sync|verify|members|resolve|rollback|backup|restore> [flags]")
	}
	defaultDir := filepath.Join(datadir.Config(), "hub")
	sub, rest := args[0], args[1:]

	printJSON := func(v any) error {
		b, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		fmt.Println(string(b))
		return nil
	}

	switch sub {
	case "bootstrap":
		fs := flag.NewFlagSet("hub bootstrap", flag.ContinueOnError)
		dir := fs.String("dir", defaultDir, "hub directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 2 {
			return fmt.Errorf("usage: axon hub bootstrap [-dir DIR] <kind> <name> [can...]")
		}
		h, err := hub.Open(*dir, "hub")
		if err != nil {
			return err
		}
		signed, err := h.BootstrapFirst(hub.Manifest{
			Kind: hub.Kind(fs.Arg(0)),
			Name: fs.Arg(1),
			Can:  fs.Args()[2:],
		})
		if err != nil {
			return err
		}
		return printJSON(signed)

	case "join":
		fs := flag.NewFlagSet("hub join", flag.ContinueOnError)
		dir := fs.String("dir", defaultDir, "hub directory")
		from := fs.String("from", "", "parent agent ref (e.g. coder)")
		body := fs.String("body", "", "agent body")
		rulesRaw := fs.String("rules", "", "comma-separated k=v rules")
		approveBy := fs.String("approve-by", "", "optional trusted approver key to approve immediately")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 2 {
			return fmt.Errorf("usage: axon hub join [-dir DIR] [-from PARENT] <kind> <name> [can...]")
		}
		h, err := hub.Open(*dir, "hub")
		if err != nil {
			return err
		}
		m := hub.Manifest{
			Kind:  hub.Kind(fs.Arg(0)),
			Name:  fs.Arg(1),
			From:  *from,
			Body:  *body,
			Can:   fs.Args()[2:],
			Rules: parseRulesFlag(*rulesRaw),
		}
		if m.From != "" {
			pinned, _, err := h.PinParent(m)
			if err != nil {
				return err
			}
			m = pinned
		}
		req, err := h.RequestJoin(m)
		if err != nil {
			return err
		}
		if *approveBy != "" {
			signed, err := h.Approve(*approveBy, req.ID)
			if err != nil {
				return err
			}
			return printJSON(signed)
		}
		return printJSON(req)

	case "members":
		fs := flag.NewFlagSet("hub members", flag.ContinueOnError)
		dir := fs.String("dir", defaultDir, "hub directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		h, err := hub.Open(*dir, "hub")
		if err != nil {
			return err
		}
		return printJSON(h.Members())

	case "resolve":
		fs := flag.NewFlagSet("hub resolve", flag.ContinueOnError)
		dir := fs.String("dir", defaultDir, "hub directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: axon hub resolve [-dir DIR] <kind:name>")
		}
		h, err := hub.Open(*dir, "hub")
		if err != nil {
			return err
		}
		m, ok := h.Get(fs.Arg(0))
		if !ok {
			return hub.ErrMemberNotFound
		}
		eff, err := h.ResolveEffective(m)
		if err != nil {
			return err
		}
		return printJSON(eff)

	case "rollback":
		fs := flag.NewFlagSet("hub rollback", flag.ContinueOnError)
		dir := fs.String("dir", defaultDir, "hub directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 3 {
			return fmt.Errorf("usage: axon hub rollback [-dir DIR] <approver-key> <member-key> <version>")
		}
		ver, err := strconv.Atoi(fs.Arg(2))
		if err != nil {
			return err
		}
		h, err := hub.Open(*dir, "hub")
		if err != nil {
			return err
		}
		rolled, err := h.Rollback(fs.Arg(0), fs.Arg(1), ver)
		if err != nil {
			return err
		}
		return printJSON(rolled)

	case "revoke":
		fs := flag.NewFlagSet("hub revoke", flag.ContinueOnError)
		dir := fs.String("dir", defaultDir, "hub directory")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 2 {
			return fmt.Errorf("usage: axon hub revoke [-dir DIR] <approver-key> <member-key>")
		}
		h, err := hub.Open(*dir, "hub")
		if err != nil {
			return err
		}
		if err := h.Revoke(fs.Arg(0), fs.Arg(1)); err != nil {
			return err
		}
		return printJSON(map[string]string{"revoked": fs.Arg(1)})

	case "sync":
		fs := flag.NewFlagSet("hub sync", flag.ContinueOnError)
		dir := fs.String("dir", defaultDir, "hub directory")
		cachePath := fs.String("cache", "", "offline cache file path")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if strings.TrimSpace(*cachePath) == "" {
			return fmt.Errorf("usage: axon hub sync [-dir DIR] -cache <cache-file>")
		}
		h, err := hub.Open(*dir, "hub")
		if err != nil {
			return err
		}
		c, err := hub.OpenCache(*cachePath, h.PublicKey())
		if err != nil {
			return err
		}
		if err := c.SyncFromHub(h); err != nil {
			return err
		}
		return printJSON(map[string]any{"synced": len(h.Members()), "revocations": len(h.Revocations())})

	case "verify":
		fs := flag.NewFlagSet("hub verify", flag.ContinueOnError)
		cachePath := fs.String("cache", "", "offline cache file path")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if strings.TrimSpace(*cachePath) == "" || fs.NArg() < 1 {
			return fmt.Errorf("usage: axon hub verify -cache <cache-file> <member-key>")
		}
		c, err := hub.OpenCacheFile(*cachePath)
		if err != nil {
			return err
		}
		m, ok := c.Get(fs.Arg(0))
		if !ok {
			return hub.ErrRevoked
		}
		return printJSON(m)

	case "backup":
		fs := flag.NewFlagSet("hub backup", flag.ContinueOnError)
		dir := fs.String("dir", defaultDir, "hub directory")
		pass := fs.String("passphrase", os.Getenv("AXON_HUB_BACKUP_PASSPHRASE"), "passphrase to encrypt the backup")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: axon hub backup [-dir DIR] [-passphrase <pass>] <out-file>")
		}
		h, err := hub.Open(*dir, "hub")
		if err != nil {
			return err
		}
		secret := *pass
		if strings.TrimSpace(secret) == "" {
			secret = defaultMachineBackupKey()
		}
		data, err := h.ExportEncryptedBackup(secret)
		if err != nil {
			return err
		}
		return os.WriteFile(fs.Arg(0), data, 0o600)

	case "restore":
		fs := flag.NewFlagSet("hub restore", flag.ContinueOnError)
		dir := fs.String("dir", defaultDir, "hub directory")
		pass := fs.String("passphrase", os.Getenv("AXON_HUB_BACKUP_PASSPHRASE"), "passphrase to decrypt the backup")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: axon hub restore [-dir DIR] [-passphrase <pass>] <in-file>")
		}
		data, err := os.ReadFile(fs.Arg(0))
		if err != nil {
			return err
		}
		secret := *pass
		if strings.TrimSpace(secret) == "" {
			secret = defaultMachineBackupKey()
		}
		h, err := hub.RestoreEncryptedBackup(*dir, data, secret)
		if err != nil {
			return err
		}
		return printJSON(h.Members())

	default:
		return fmt.Errorf("unknown hub subcommand %q", sub)
	}
}

func defaultMachineBackupKey() string {
	host, _ := os.Hostname()
	return "axon-machine-backup:" + host + ":" + datadir.Config()
}

func parseRulesFlag(raw string) map[string]string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	out := map[string]string{}
	for _, part := range strings.Split(raw, ",") {
		if k, v, ok := strings.Cut(strings.TrimSpace(part), "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return out
}
