package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/recall"
	"github.com/atakang7/axon/v2/internal/update"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/config"
	"github.com/atakang7/axon/v2/internal/daemon"
	"github.com/atakang7/axon/v2/internal/desk"
	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/persona"
	"github.com/atakang7/axon/v2/internal/private"
	"github.com/atakang7/axon/v2/internal/timers"
	"github.com/atakang7/axon/v2/internal/voice"
)

// runEnv is `axon env`: this machine's environment daemon.
//
//	axon env [-name pc] [-folder DIR] [-listen 0.0.0.0:19336]   run it
//	axon env install [-name pc] [-folder DIR]                    start it at every login
//	axon env uninstall                                           stop doing that
//	axon env offer [-json]                                       daemons elsewhere and none here? say so
//	axon env decline                                             never offer again on this machine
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
		case "offer":
			return offerEnv(args[1:])
		case "phone":
			return phoneCmd(args[1:])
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
	if os.Getenv(envChildEnv) != "1" {
		return superviseEnv()
	}
	// A daemon runs for days: it takes releases on start, like every axon,
	// and again every few hours, restarting into the new one.
	startAutoUpdate()
	if exe, err := executable(); err == nil {
		defer time.AfterFunc(envProvenAfter, update.Begin(exe).Passed).Stop()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ln, err := daemon.Listen(opts.listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	mgr, cycles := newEnvControl(opts, newControlWorkerFactory(opts.folder), daemon.StateDir())
	work := feedback.Mesh{Manager: mgr}
	router := feedback.New(work)
	router.Quiet = quiet
	router.Tally = &feedback.Tally{File: filepath.Join(daemon.StateDir(), "trust.json")}
	router.Keep(known(), filepath.Join(daemon.StateDir(), "waiting.json"))
	memory := voice.LoadCompanionMemory(known(), voiceDir())
	router.Remember = func(speaker, text string) { memory.Record(time.Now(), speaker, text) }
	var places atomic.Int32
	page := newPhonePage(ownNetwork, private.Net.Secure, opts.name, filepath.Join(daemon.StateDir(), "push.json"), known())
	d := &daemon.Daemon{
		ProjectAt: recall.ProjectAt,
		Name:      opts.name,
		Folder:    opts.folder,
		MountDir:  opts.mountDir,
		Token:     axon.String("AXON_ENVD_TOKEN"),
		Control:   mgr,
		Feedback:  router,
		Phone:     page,
		Dossier:   persona.LoadDossier(known(), voiceDir()),
	}
	mgr.SetKnown(d.Dossier.ForWork)
	sites := previewSites(d, mgr, router, opts.listen)
	defer sites.Close()
	d.Preview, router.Page = sites, sites.Open
	group := newTogether(mgr)
	kept := timers.New(known())
	kept.Self = opts.name
	if group != nil {
		kept.Mine = func(on string) bool { return group.Mine(jobTimers, on) }
	}
	mgr.SetTimers(kept)
	go kept.Run(ctx, func(t timers.Timer, line string, told func()) {
		router.Remind(line, t.FiresAt, told, func() bool { return kept.Still(t) })
	})
	if err := mgr.KeepLater(filepath.Join(daemon.StateDir(), "later.json")); err != nil {
		fmt.Fprintf(os.Stderr, "axon env: work cannot wait for a computer that is off: %v\n", err)
	}
	go work.Follow(ctx, router)
	if settings, err := axon.Load(); err == nil {
		go sendWaiting(ctx, runSink(settings))
	}
	go localSessions().NotBegun(ctx, 5*time.Second, func(line string, told func()) {
		router.Remind(line, time.Now(), told, nil)
	})
	// Places away from the computer listen too, but nobody hears them there.
	user := hands{desk.NewPlatformDesktop(), group, func() bool { return router.Listeners() > int(places.Load()) }}
	there := reach{opts.name, group, sync.OnceValue(func() *desk.Toolset {
		return desk.NewDefaultToolset(openRouterVisionChecker())
	})}
	ph := newPhone(ctx, mgr, router, group, &places, user, there)
	router.Ask, router.Got, d.Hand, d.Reach = ph.Ask, ph.Got, user, there
	calls := &phoneCaller{phones: page.phones, added: page.added, news: remoteNews{feedback.Local{Router: router}, &places}, away: user.away, at: func(ctx context.Context) string { return addressOnNetwork(ctx, ownNetwork, opts.listen) }}
	if group != nil {
		calls.mine = func(home string) bool { return group.Mine(jobCalls, home) }
		calls.news.From = func() time.Time { return group.LastDone(jobCalls) }
		group.Busy = func() []string {
			var jobs []string
			if ph.Serving() {
				jobs = append(jobs, jobPhone)
			}
			if calls.serving.Load() {
				jobs = append(jobs, jobCalls)
			}
			return jobs
		}
		d.Together = group
		mgr.SetDoes(func(machine string) []string { return does(group, machine) })
		go group.Run(ctx)
	}
	// What could not be told by the end is told after it: they get to say so.
	telling, enough := context.WithCancel(ctx)
	var told sync.WaitGroup
	told.Go(func() { ph.Run(telling) })
	told.Go(func() { calls.Run(telling) })
	defer func() {
		enough()
		done := make(chan struct{})
		go func() { told.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}()
	ctx, swapped := envKeepUpdated(ctx, func() int64 {
		return d.Busy() + int64(workingAgents(mgr)+cycles.Running())
	})
	fmt.Fprintf(os.Stderr, "axon env %q %s on %s, folder %s\n", d.Name, version, opts.listen, d.Folder)
	if err := d.Serve(ctx, ln); err != nil {
		return err
	}
	if exe := swapped(); exe != "" {
		fmt.Fprintf(os.Stderr, "axon env %q: restarting into the new release\n", d.Name)
		// the supervisor starts the new binary at the same path
		_ = exe
	}
	return nil
}

// envUpdateEvery is how often a running daemon checks for a release.
var envUpdateEvery = 5 * time.Minute

// envKeepUpdated checks for a release every envUpdateEvery. When one is
// swapped in it ends the returned context, so the daemon lets go of its port
// first, and swapped then names the binary to restart into.
func envKeepUpdated(parent context.Context, busy func() int64) (context.Context, func() string) {
	if os.Getenv("AXON_NO_AUTO_UPDATE") == "1" || version == "dev" {
		return parent, func() string { return "" }
	}
	ctx, cancel := context.WithCancel(parent)
	var exe atomic.Value
	exe.Store("")
	go func() {
		lastErr := ""
		for {
			select {
			case <-ctx.Done():
				cancel()
				return
			case <-time.After(envUpdateEvery):
			}
			path, err := executable()
			if err != nil || path == "" || held() {
				continue
			}
			uctx, ucancel := context.WithTimeout(ctx, updateWait)
			res, err := update.Run(uctx, updateOf(path))
			ucancel()
			if err != nil && err.Error() != lastErr {
				fmt.Fprintln(os.Stderr, "axon env:", err)
				lastErr = err.Error()
			}
			if res.Swapped {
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
}

func parseEnvFlags(args []string) (envFlags, error) {
	host, _ := os.Hostname()
	cwd, _ := os.Getwd()
	var o envFlags
	fs := flag.NewFlagSet("env", flag.ContinueOnError)
	fs.StringVar(&o.name, "name", firstNonEmpty(axon.String("AXON_ENV_NAME"), strings.ToLower(host)), "name this machine announces")
	fs.StringVar(&o.folder, "folder", firstNonEmpty(axon.String("AXON_ENV_FOLDER"), envFolder(cwd)), "folder this machine offers; commands run here by default")
	fs.StringVar(&o.mountDir, "mount-dir", axon.String("AXON_ENV_MOUNT_DIR"), "where other machines' shares are mounted (default ~/axon-share)")
	fs.StringVar(&o.listen, "listen", firstNonEmpty(axon.String("AXON_ENV_LISTEN"), defaultEnvListen()), "address to listen on")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("axon env: unexpected %q; subcommands are install, uninstall, phone, offer and decline", fs.Arg(0))
	}
	return o, nil
}

func defaultEnvListen() string { return fmt.Sprintf("0.0.0.0:%d", daemon.Port) }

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
	where, err := autostartInstall(loginCommand(exe, opts))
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
	Others []daemon.Status `json:"others,omitempty"`
	Folder string          `json:"folder,omitempty"`
}

// findEnvOffer is the offer for this machine, or an empty one when the user
// declined it before or there is nothing to offer.
func findEnvOffer(ctx context.Context) envOffer {
	if _, err := os.Stat(envDeclinedPath()); err == nil {
		return envOffer{}
	}
	others := daemon.Offer(ctx)
	if len(others) == 0 {
		return envOffer{}
	}
	cwd, _ := os.Getwd()
	return envOffer{Others: others, Folder: firstNonEmpty(axon.String("AXON_ENV_FOLDER"), envFolder(cwd))}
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

// envCommand is /env in a session: list the daemons, install one here, or
// decline the offer. It answers in one notice, errors included.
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
	found := (&daemon.Envs{Token: axon.String("AXON_ENVD_TOKEN")}).Discover(ctx)
	if len(found) == 0 {
		return "no axon env daemon answers here or on the network; /env install starts one on this machine."
	}
	lines := make([]string, len(found))
	for i, e := range found {
		lines[i] = fmt.Sprintf("%s  %s/%s  %s  %s", e.Name, e.OS, e.Arch, e.Addr, e.Folder)
	}
	return strings.Join(lines, "\n")
}

func envDeclinedPath() string { return filepath.Join(config.UserDir(), "env-declined") }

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
