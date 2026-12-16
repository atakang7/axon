package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/atakang7/axon/v2"
)

// runEnv is `axon env`: this machine's environment daemon.
//
//	axon env [-name pc] [-folder DIR] [-listen 0.0.0.0:19336]   run it
//	axon env install [-name pc] [-folder DIR]                    start it at every login
//	axon env uninstall                                           stop doing that
//
// The environment owns the daemon: a login item on a PC, a container in a pod.
// Axon itself never starts one.
func runEnv(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			return installEnv(args[1:])
		case "uninstall":
			return uninstallEnv()
		}
	}
	opts, err := parseEnvFlags(args)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	d := &axon.EnvDaemon{Name: opts.name, Folder: opts.folder, MountDir: opts.mountDir, Token: axon.String("AXON_ENVD_TOKEN")}
	fmt.Fprintf(os.Stderr, "axon env %q on %s, folder %s\n", d.Name, opts.listen, d.Folder)
	return axon.ServeEnv(ctx, d, opts.listen)
}

type envFlags struct {
	name, folder, mountDir, listen string
}

func parseEnvFlags(args []string) (envFlags, error) {
	host, _ := os.Hostname()
	cwd, _ := os.Getwd()
	var o envFlags
	fs := flag.NewFlagSet("env", flag.ContinueOnError)
	fs.StringVar(&o.name, "name", firstNonEmpty(axon.String("AXON_ENV_NAME"), strings.ToLower(host)), "name this machine announces")
	fs.StringVar(&o.folder, "folder", firstNonEmpty(axon.String("AXON_ENV_FOLDER"), cwd), "folder this machine offers; commands run here by default")
	fs.StringVar(&o.mountDir, "mount-dir", axon.String("AXON_ENV_MOUNT_DIR"), "where other machines' shares are mounted (default ~/axon-share)")
	fs.StringVar(&o.listen, "listen", firstNonEmpty(axon.String("AXON_ENV_LISTEN"), fmt.Sprintf("0.0.0.0:%d", axon.EnvPort)), "address to listen on")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("axon env: unexpected %q; subcommands are install and uninstall", fs.Arg(0))
	}
	return o, nil
}

func installEnv(args []string) error {
	opts, err := parseEnvFlags(args)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("axon env install: cannot find this axon binary: %w", err)
	}
	cmd := []string{exe, "env", "-name", opts.name, "-folder", opts.folder}
	where, err := autostartInstall(cmd)
	if err != nil {
		return err
	}
	fmt.Printf("axon env %q starts at every login (%s), offering %s.\n", opts.name, where, opts.folder)
	return nil
}

func uninstallEnv() error {
	where, err := autostartRemove()
	if errors.Is(err, os.ErrNotExist) {
		fmt.Println("axon env was not set to start at login; nothing to remove.")
		return nil
	}
	if err != nil {
		return err
	}
	fmt.Printf("axon env no longer starts at login (removed %s).\n", where)
	return nil
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
