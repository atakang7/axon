package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/acp/secrets"
	"github.com/atakang7/axon/v2/daemon"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/helper"
	"github.com/atakang7/axon/v2/daemon/policy"
	"github.com/atakang7/axon/v2/daemon/runner"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/daemon/timers"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/datadir"
	"github.com/atakang7/axon/v2/internal/proctree"
)

// commands are the words the program axon-daemon answers to.
var commands = map[string]func(args []string) error{
	"allow":  allowCmd,
	"env":    Run,
	"hub":    hubCmd,
	"key":    keyCmd,
	"tools":  func(args []string) error { return Tools(args, piece.Version) },
	"who":    func([]string) error { return Who(stateStore) },
	"window": Bridge,
}

// Main is the program axon-daemon.
func Main(args []string) error {
	if len(args) > 0 {
		if do, ok := commands[args[0]]; ok {
			return do(args[1:])
		}
	}
	return fmt.Errorf("%w: axon-daemon allow|env|hub|key|tools|who|window", piece.ErrUsage)
}

// Run is `axon env`: this machine's environment daemon.
//
//	axon env [-name pc] [-folder DIR] [-listen 0.0.0.0:19336]   run it
//	axon env install [-name pc] [-folder DIR]                    start it at every login
//	axon env uninstall                                           stop doing that
//	axon env list                                                the daemons axon can reach
//	axon env offer [-json]                                       daemons elsewhere and none here? say so
//	axon env decline                                             never offer again on this machine
//
// The launcher keeps it running. It is a login item on a PC and the container in
// a pod; a window starts one that listens to this machine alone.
func Run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "install":
			return installEnv(args[1:])
		case "uninstall":
			return uninstallEnv()
		case "list":
			fmt.Println(listEnvs(context.Background()))
			return nil
		case "offer":
			return offerEnv(args[1:])
		case "decline":
			return declineEnv()
		}
	}
	opts, err := parseEnvFlags(args)
	if err != nil {
		return fmt.Errorf("%w: %w", piece.ErrUsage, err)
	}
	// Everything in this process, and every axon it starts, looks for the
	// daemon where this one listens, with the same keys.
	for k, v := range map[string]string{"AXON_ENV_LISTEN": opts.listen, "AXON_ENV_NAME": opts.name, "AXON_KEY_DIR": opts.keyDir} {
		if err := os.Setenv(k, v); err != nil {
			return err
		}
	}
	return serve(opts)
}

// serve is the daemon itself.
func serve(opts envFlags) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	keys, err := trust.Open("", opts.name)
	if err != nil {
		return err
	}
	// One whose launcher is gone still serves: leave it be, and take over once
	// it ends. Only a daemon holding this machine's own key counts as ours.
	road, status := keys.Client(500*time.Millisecond), trust.URL(home.Addr())+"/status"
	for answers(road, status) {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
	var d *daemon.Daemon
	may := runner.May{
		Fetch: func(ctx context.Context, who, pkg string) error { return d.MayDownload(ctx, who, pkg) },
		Use: func(ctx context.Context, who, job string, call policy.Call) error {
			return d.MayUse(ctx, who, job, call)
		},
	}
	mgr := newEnvControl(opts, keys, runner.NewStandardBus(opts.folder, may).Factory(), envStateDir())
	stStore := stateStore()
	stWriter := state.NewWriter(state.WriterOptions{
		Machine:  opts.name,
		StateDir: envStateDir(),
		Store:    stStore,
		Redact:   secrets.Cleaner(datadir.Credentials()),
		PIDAlive: proctree.PIDAlive,
	})
	defer stWriter.Close()

	d = &daemon.Daemon{
		Name:        opts.name,
		Folder:      opts.folder,
		MountDir:    opts.mountDir,
		Keys:        keys,
		Control:     mgr,
		IsHub:       opts.isHub,
		HubDir:      opts.hubDir,
		MembersDir:  filepath.Join(datadir.Config(), "hub"),
		PolicyTrace: env("AXON_POLICY_TRACE"),
		StateDir:    envStateDir(),
		StateWriter: stWriter,
		StateStore:  stStore,
		PIDAlive:    proctree.PIDAlive,
	}
	if hasDesktop() { // someone could sit here, so pc-helper is offered
		pc := helper.New()
		defer pc.Close()
		d.Desktop, d.Helper = true, pc
	}
	kept := timers.Open(filepath.Join(envStateDir(), "timers.json"), func(label string, _ time.Duration) {
		mgr.Announce(timers.Line(label))
	})
	d.Timers = kept
	go kept.Run(ctx)
	piece.OnReplaced(func() bool { // the launcher starts the new one
		if d.Busy()+int64(workingAgents(mgr)) > 0 {
			return false
		}
		log.Printf("axon env %q: restarting into the new release", d.Name)
		stop()
		return true
	})
	log.Printf("axon env %q %s on %s, folder %s", d.Name, piece.Version, opts.listen, d.Folder)
	return daemon.Serve(ctx, d, opts.listen)
}

func answers(road *http.Client, url string) bool {
	resp, err := road.Get(url)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

type envFlags struct {
	name, folder, mountDir, listen string
	isHub                          bool
	keyDir, hubDir                 string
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
	fs.BoolVar(&o.isHub, "hub", false, "run as a Hub machine (outside door never opens)")
	fs.StringVar(&o.keyDir, "key-dir", key.Dir(), "folder holding this machine's key and the machines you approved")
	fs.StringVar(&o.hubDir, "hub-dir", env("AXON_HUB_DIR"), "folder holding Hub state for signed manifest verification")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("axon env: unexpected %q; subcommands are install, uninstall, offer and decline", fs.Arg(0))
	}
	return o, nil
}

func defaultEnvListen() string { return fmt.Sprintf("0.0.0.0:%d", home.Port) }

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
	where, err := piece.Ask(context.Background(), piece.Launcher, append([]string{"login", "on", "env"}, loginArgs(opts)...)...)
	if err != nil {
		return "", err
	}
	_ = os.Remove(envDeclinedPath())
	return fmt.Sprintf("axon env %q starts at every login (%s), offering %s.", opts.name, where, opts.folder), nil
}

// envOffer is what `axon env offer -json` prints for axon UI: the daemons on
// other machines, and the folder an install here would offer. Empty when
// there is nothing to offer.
type envOffer struct {
	Others []client.Status `json:"others,omitempty"`
	Folder string          `json:"folder,omitempty"`
}

// findEnvOffer is the offer for this machine, or an empty one when the user
// declined it before or there is nothing to offer.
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

// listEnvs is one line per daemon axon can reach.
func listEnvs(ctx context.Context) string {
	keys, err := trust.Open("", home.MachineName())
	if err != nil {
		return "this machine's key could not be opened: " + err.Error()
	}
	found := (&client.Envs{Keys: keys}).Discover(ctx)
	if len(found) == 0 {
		return "no axon env daemon answers here or on the network; /env install starts one on this machine."
	}
	lines := make([]string, len(found))
	for i, e := range found {
		switch {
		case !e.Trusted():
			lines[i] = fmt.Sprintf("%s  %s  not approved here: axon key approve %s", e.Name, e.Addr, e.Name)
		case e.Waiting:
			lines[i] = fmt.Sprintf("%s  %s  waits for your yes there: axon key approve %s", e.Name, e.Addr, home.MachineName())
		default:
			lines[i] = fmt.Sprintf("%s  %s/%s  %s  %s", e.Name, e.OS, e.Arch, e.Addr, e.Folder)
		}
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
	where, err := piece.Ask(context.Background(), piece.Launcher, "login", "off", "env")
	if err != nil {
		return err
	}
	if where == "" {
		fmt.Println("axon env was not set to start at login; nothing to remove.")
		return nil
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

// loginArgs are what axon env is started with at every login. They name all that is not the
// default, because the login may not see today's environment.
func loginArgs(opts envFlags) []string {
	argv := []string{"-name", opts.name, "-folder", opts.folder}
	if opts.listen != "" && opts.listen != defaultEnvListen() {
		argv = append(argv, "-listen", opts.listen)
	}
	if opts.mountDir != "" {
		argv = append(argv, "-mount-dir", opts.mountDir)
	}
	if opts.isHub {
		argv = append(argv, "-hub")
	}
	if opts.keyDir != "" && opts.keyDir != filepath.Join(datadir.Config(), "keys") {
		argv = append(argv, "-key-dir", opts.keyDir)
	}
	if opts.hubDir != "" {
		argv = append(argv, "-hub-dir", opts.hubDir)
	}
	return argv
}
