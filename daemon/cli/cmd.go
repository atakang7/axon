package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/daemon"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/control"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/autostart"
	"github.com/atakang7/axon/v2/internal/datadir"
	"github.com/atakang7/axon/v2/internal/proctree"
	"github.com/atakang7/axon/v2/internal/proglog"
)

// Hooks is what the program hands the daemon: its version, how it updates, how
// it starts a coding agent, and what it can't know by itself. The daemon itself knows
// neither Coder nor Voice.
type Hooks struct {
	Version         string
	StartAutoUpdate func()
	// CheckUpdate checks for a newer release and swaps the binary if appropriate.
	// It returns (newExePath, true) when a new release was installed.
	CheckUpdate   func(ctx context.Context) (string, bool)
	WorkerFactory func(baseFolder string) control.WorkerFactory
	// Timers keeps the user's timers in file and says each one that is done.
	Timers func(file string, say func(line string)) Timers
	// Redact takes the secrets this machine knows out of a log line.
	Redact func(string) string
	// Desktop says someone could be sitting at this machine.
	Desktop bool
}

// Timers are served over HTTP and run until ctx ends.
type Timers interface {
	http.Handler
	Run(ctx context.Context)
}

// Run is `axon env`: this machine's environment daemon.
//
//	axon env [-name pc] [-folder DIR] [-listen 0.0.0.0:19336]   run it
//	axon env install [-name pc] [-folder DIR]                    start it at every login
//	axon env uninstall                                           stop doing that
//	axon env offer [-json]                                       daemons elsewhere and none here? say so
//	axon env decline                                             never offer again on this machine
//
// The environment owns the daemon: a login item on a PC, a container in a pod.
// Axon itself never starts one.
func Run(args []string, h Hooks) error {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			return installEnv(args[1:])
		case "uninstall":
			return uninstallEnv()
		case "offer":
			return offerEnv(args[1:])
		case "decline":
			return declineEnv()
		}
	}
	opts, err := parseEnvFlags(args)
	if err != nil {
		return err
	}
	// Everything in this process, and every axon it starts, looks for the
	// daemon where this one listens.
	if err := os.Setenv("AXON_ENV_LISTEN", opts.listen); err != nil {
		return err
	}
	return proglog.Run("daemon", h.Redact, func() error {
		if os.Getenv(ChildEnv) != "1" {
			return superviseEnv()
		}
		return serve(opts, h)
	})
}

// serve is the daemon itself.
func serve(opts envFlags, h Hooks) error {
	// A daemon runs for days: it takes releases on start, like every axon,
	// and again every few hours, restarting into the new one.
	if h.StartAutoUpdate != nil {
		h.StartAutoUpdate()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var workers control.WorkerFactory
	if h.WorkerFactory != nil {
		workers = h.WorkerFactory(opts.folder)
	}
	mgr := newEnvControl(opts, workers, envStateDir())
	d := &daemon.Daemon{
		Name:        opts.name,
		Folder:      opts.folder,
		MountDir:    opts.mountDir,
		Token:       env("AXON_ENVD_TOKEN"),
		Control:     mgr,
		Desktop:     h.Desktop,
		IsHub:       opts.isHub,
		HubDir:      opts.hubDir,
		PolicyTrace: env("AXON_POLICY_TRACE"),
		StateDir:    envStateDir(),
		PIDAlive:    proctree.PIDAlive,
	}
	if opts.useMTLS() {
		keyDir := opts.keyDir
		if keyDir == "" {
			keyDir = envStateDir()
		}
		peersPath := opts.peersPath
		if peersPath == "" {
			peersPath = filepath.Join(keyDir, "peers.txt")
		}
		id, err := trust.LoadOrCreate(keyDir, opts.name)
		if err != nil {
			return err
		}
		peers, err := trust.NewList(peersPath)
		if err != nil {
			return err
		}
		d.Token = "" // bearer token is never accepted when mTLS is active
		d.TLSConfig = trust.ServerTLSConfig(id, peers)
		d.Authenticator = trust.MTLSAuth{Peers: peers}
	}
	if h.Timers != nil {
		timers := h.Timers(filepath.Join(envStateDir(), "timers.json"), func(line string) {
			mgr.Announce(line)
		})
		d.Timers = timers
		go timers.Run(ctx)
	}
	ctx, swapped := KeepUpdated(ctx, h.Version, h.CheckUpdate, func() int64 {
		return d.Busy() + int64(workingAgents(mgr))
	})
	log.Printf("axon env %q %s on %s, folder %s", d.Name, h.Version, opts.listen, d.Folder)
	if err := daemon.Serve(ctx, d, opts.listen); err != nil {
		return err
	}
	if exe := swapped(); exe != "" {
		log.Printf("axon env %q: restarting into the new release", d.Name)
		// the supervisor starts the new binary at the same path
		_ = exe
	}
	return nil
}

// UpdateEvery is how often a running daemon checks for a release.
var UpdateEvery = 5 * time.Minute

// KeepUpdated checks for a release every UpdateEvery. When one is
// swapped in it ends the returned context, so the daemon lets go of its port
// first, and swapped then names the binary to restart into.
func KeepUpdated(parent context.Context, version string, check func(ctx context.Context) (string, bool), busy func() int64) (context.Context, func() string) {
	if os.Getenv("AXON_NO_AUTO_UPDATE") == "1" || version == "dev" || check == nil {
		return parent, func() string { return "" }
	}
	ctx, cancel := context.WithCancel(parent)
	var exe atomic.Value
	exe.Store("")
	go func() {
		for {
			select {
			case <-ctx.Done():
				cancel()
				return
			case <-time.After(UpdateEvery):
			}
			uctx, ucancel := context.WithTimeout(ctx, 2*time.Minute)
			path, updated := check(uctx)
			ucancel()
			if updated {
				exe.Store(path)
				// Restart only once no command is running: a render keeps going.
				for busy() > 0 {
					select {
					case <-ctx.Done():
						return
					case <-time.After(5 * time.Second):
					}
				}
				cancel()
				return
			}
		}
	}()
	return ctx, func() string { return exe.Load().(string) }
}

type envFlags struct {
	name, folder, mountDir, listen string
	mtls, insecureHTTP, isHub      bool
	keyDir, peersPath, hubDir      string
	listenExplicit                 bool
}

func (o envFlags) useMTLS() bool {
	if o.insecureHTTP {
		return false
	}
	if o.mtls || o.keyDir != "" || o.peersPath != "" || env("AXON_ENVD_TOKEN") != "" {
		return true
	}
	if o.listenExplicit && isLoopbackListen(o.listen) {
		return false
	}
	return true
}

func isLoopbackListen(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func parseEnvFlags(args []string) (envFlags, error) {
	host, _ := os.Hostname()
	cwd, _ := os.Getwd()
	var o envFlags
	fs := flag.NewFlagSet("env", flag.ContinueOnError)
	fs.StringVar(&o.name, "name", firstNonEmpty(env("AXON_ENV_NAME"), strings.ToLower(host)), "name this machine announces")
	fs.StringVar(&o.folder, "folder", firstNonEmpty(env("AXON_ENV_FOLDER"), envFolder(cwd)), "folder this machine offers; commands run here by default")
	fs.StringVar(&o.mountDir, "mount-dir", env("AXON_ENV_MOUNT_DIR"), "where other machines' shares are mounted (default ~/axon-share)")
	fs.StringVar(&o.listen, "listen", firstNonEmpty(env("AXON_ENV_LISTEN"), defaultEnvListen()), "address to listen on")
	fs.BoolVar(&o.mtls, "mtls", false, "require per-machine Ed25519 mutual TLS")
	fs.BoolVar(&o.insecureHTTP, "insecure-http", false, "allow plain HTTP without mutual TLS (local dev/tests only)")
	fs.BoolVar(&o.isHub, "hub", false, "run as a Hub machine (outside door never opens)")
	fs.StringVar(&o.keyDir, "key-dir", env("AXON_KEY_DIR"), "folder holding this machine's sealed private key")
	fs.StringVar(&o.peersPath, "peers", env("AXON_PEERS_FILE"), "file listing approved peer public keys")
	fs.StringVar(&o.hubDir, "hub-dir", env("AXON_HUB_DIR"), "folder holding Hub state for signed manifest verification")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "listen" {
			o.listenExplicit = true
		}
	})
	if fs.NArg() > 0 {
		return o, fmt.Errorf("axon env: unexpected %q; subcommands are install, uninstall, offer and decline", fs.Arg(0))
	}
	return o, nil
}

func defaultEnvListen() string { return fmt.Sprintf("0.0.0.0:%d", client.Port) }

func installEnv(args []string) error {
	opts, err := parseEnvFlags(args)
	if err != nil {
		return err
	}
	msg, err := installEnvHere(opts)
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

// installEnvHere makes this machine start its daemon at every login, starts it
// now, and says so.
func installEnvHere(opts envFlags) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("axon env install: cannot find this axon binary: %w", err)
	}
	where, err := autostart.Install(loginCommand(exe, opts))
	if err != nil {
		return "", err
	}
	_ = os.Remove(envDeclinedPath())
	return fmt.Sprintf("axon env %q starts at every login (%s), offering %s.", opts.name, where, opts.folder), nil
}

// Offer is what `axon env offer -json` prints for axon UI: the daemons on
// other machines, and the folder an install here would offer. Empty when
// there is nothing to offer.
type Offer struct {
	Others []client.Status `json:"others,omitempty"`
	Folder string          `json:"folder,omitempty"`
}

type envOffer = Offer

// FindOffer is the offer for this machine, or an empty one when the user
// declined it before or there is nothing to offer.
func FindOffer(ctx context.Context) Offer { return findEnvOffer(ctx) }

func findEnvOffer(ctx context.Context) envOffer {
	if _, err := os.Stat(envDeclinedPath()); err == nil {
		return envOffer{}
	}
	others := client.Offer(ctx)
	if len(others) == 0 {
		return envOffer{}
	}
	cwd, _ := os.Getwd()
	return envOffer{Others: others, Folder: firstNonEmpty(env("AXON_ENV_FOLDER"), envFolder(cwd))}
}

// String is the offer as one question, with both answers.
func (o envOffer) String() string {
	names := make([]string, len(o.Others))
	for i, e := range o.Others {
		names[i] = e.Name
	}
	return fmt.Sprintf("axon env runs on %s but not on this machine. Install it here, offering %s, so they can run commands on it?\n"+
		"  yes: axon env install   no: axon env decline   (in a session: /env install, /env no)",
		strings.Join(names, ", "), o.Folder)
}

func offerEnv(args []string) error {
	fs := flag.NewFlagSet("env offer", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the offer as JSON, for axon UI")
	if err := fs.Parse(args); err != nil {
		return err
	}
	o := findEnvOffer(context.Background())
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(o)
	}
	if len(o.Others) > 0 {
		fmt.Println(o)
	}
	return nil
}

func declineEnv() error {
	msg, err := declineEnvHere()
	if err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

// declineEnvHere remembers that this machine does not want a daemon, so the
// offer is not made again.
func declineEnvHere() (string, error) {
	p := envDeclinedPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", fmt.Errorf("axon env decline: %w", err)
	}
	if err := os.WriteFile(p, []byte("declined; delete this file or run `axon env install` to change your mind\n"), 0o644); err != nil {
		return "", fmt.Errorf("axon env decline: %w", err)
	}
	return "axon will not offer axon env on this machine again; `axon env install` still installs it.", nil
}

// Command is /env in a session: list the daemons, install one here, or
// decline the offer. It answers in one notice, errors included.
func Command(arg string) string { return envCommand(arg) }

func envCommand(arg string) string {
	var msg string
	var err error
	switch strings.TrimSpace(arg) {
	case "":
		msg = listEnvs(context.Background())
	case "install", "yes":
		var opts envFlags
		if opts, err = parseEnvFlags(nil); err == nil {
			msg, err = installEnvHere(opts)
		}
	case "no", "decline":
		msg, err = declineEnvHere()
	default:
		return fmt.Sprintf("/env %s: unknown; use /env, /env install or /env no", arg)
	}
	if err != nil {
		return err.Error()
	}
	return msg
}

// listEnvs is one line per daemon axon can reach.
func listEnvs(ctx context.Context) string {
	found := (&client.Envs{Token: env("AXON_ENVD_TOKEN")}).Discover(ctx)
	if len(found) == 0 {
		return "no axon env daemon answers here or on the network; /env install starts one on this machine."
	}
	lines := make([]string, len(found))
	for i, e := range found {
		lines[i] = fmt.Sprintf("%s  %s/%s  %s  %s", e.Name, e.OS, e.Arch, e.Addr, e.Folder)
	}
	return strings.Join(lines, "\n")
}

func envDeclinedPath() string { return filepath.Join(datadir.Config(), "env-declined") }

// envFolder is the folder a daemon offers by default: the folder that holds
// your projects when dir is inside one (a git checkout), else dir itself.
func envFolder(dir string) string {
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return filepath.Dir(d)
		}
		up := filepath.Dir(d)
		if up == d {
			return dir
		}
		d = up
	}
}

func uninstallEnv() error {
	where, err := autostart.Remove()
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

// env is an environment variable without the newline a shell may leave on it.
func env(key string) string { return strings.TrimSpace(os.Getenv(key)) }

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}

// loginCommand is what runs at every login. It names all that is not the
// default, because the login may not see today's environment.
func loginCommand(exe string, opts envFlags) []string {
	argv := []string{exe, "env", "-name", opts.name, "-folder", opts.folder}
	if opts.listen != "" && opts.listen != defaultEnvListen() {
		argv = append(argv, "-listen", opts.listen)
	}
	if opts.mountDir != "" {
		argv = append(argv, "-mount-dir", opts.mountDir)
	}
	return argv
}
