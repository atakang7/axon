package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/coding/browser"
	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/env/client"
	"github.com/atakang7/axon/v2/env/presence"
	envtools "github.com/atakang7/axon/v2/env/tools"
	"github.com/atakang7/axon/v2/plug/tailscale"
	axon "github.com/atakang7/axon/v2/runtime"
)

// announce makes one agent visible to the user's other machines.
var announce = presence.Announce

// newAgent constructs the runtime from the resolved manifest. Every mode goes
// through here so they cannot drift into configuring the agent differently.
func newAgent(l launch, onEvent func(context.Context, axon.Event), maxIterations int) (*axon.Agent, error) {
	wd, _ := os.Getwd()

	m := l.manifest
	isCoder := l.isCoder
	if m == nil {
		loaded, err := axon.LoadManifestFS(config.CoderFS, "coder/axon.yaml")
		if err != nil {
			return nil, err
		}
		m = loaded
		isCoder = true
		if l.cfg.SystemPrompt != "" {
			m.Instructions = l.cfg.SystemPrompt
		}
	}
	// Work on a shallow copy so prompt augmentation never mutates l.manifest.
	mCopy := *m
	var envs *client.Envs
	if mCopy.HasTool("devices") {
		envs = discoverEnvs(wd)
	}
	mCopy.Instructions = mCopy.Instructions + whereHint(wd, envs, &mCopy)

	var servers []axon.MCPServer
	if isCoder {
		var hints string
		servers, hints = toolServers(l.cfg.MCPServers, mCopy.HasTool("brother"), mCopy.HasTool("judge"))
		mCopy.Instructions += hints
	}

	return axon.NewFromManifest(&mCopy, axon.ManifestOptions{
		Model:         l.model,
		ResultNote:    modeResultNote,
		ToolBundles:   map[string][]axon.Tool{"devices": envtools.Tools(envs)},
		MCPServers:    servers,
		OnEvent:       onEvent,
		OnActivity:    announce(),
		Settings:      withRecords(l.settings),
		Fresh:         l.fresh,
		Pruner:        l.side.pruner,
		Explorers:     l.side.explorers,
		MaxIterations: maxIterations,
		// The same model that answers turns also names them. A title request
		// is one cheap, tool-free call on turn 1; a dedicated model is not
		// worth a second config knob. If the call fails, axon falls back to
		// the deterministic truncation, so this can never break a turn.
		TitleModel: l.model,
	})
}

// discoverEnvs finds reachable remote-machine daemons for wd, returning nil
// when none answer (or AXON_ENVS=off).
func discoverEnvs(wd string) *client.Envs {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	e := client.Find(ctx, wd)
	if e != nil {
		e.TrustPeer = tailscale.IsPeer
	}
	return e
}

// toolServers are the MCP servers an agent gets — the configured ones, plus
// browser and brother when they are on and not configured by hand — and what
// its prompt has to say about them. brother and judge say whether the agent's
// axon.yaml lists them; what it does not list is neither started nor mentioned.
func toolServers(configured []config.MCPServer, brother, judge bool) (servers []axon.MCPServer, hints string) {
	for _, s := range configured {
		servers = append(servers, axon.MCPServer{Command: s.Command, Args: s.Args, Env: s.Env, IsolateEnv: s.IsolateEnv})
	}
	// One id per agent: its Chrome tabs are owned and labelled by it, so two
	// agents in one folder never share brother, council or browser tabs.
	agentEnv := "AXON_AGENT_ID=" + browser.NewAgentTag()
	attach := func(s *config.MCPServer, env ...string) {
		servers = append(servers, axon.MCPServer{Command: s.Command, Args: s.Args, Env: append(s.Env, env...), IsolateEnv: s.IsolateEnv})
	}
	prefs := loadModelPrefs()

	if browser.HasConfiguredBrowserMCP(configured) {
		hints += browser.SystemHint
	} else if browser.Enabled(prefs.Browser) {
		if srv := browser.PickServer(); srv != nil {
			attach(srv, agentEnv)
			hints += browser.Hint()
		}
	}

	team := ""
	switch {
	case brother && judge:
		team = "\n\n" + config.TeamRules + browser.MentorSystemHint(prefs.Maximizer)
	case brother:
		team = browser.BrotherOnlyHint
	}
	if browser.HasConfiguredMentorMCP(configured) {
		return servers, hints + team
	}
	// Brother is off unless AXON_BROTHER=1: the agent works alone and its
	// prompt never mentions brother; the bridge is a hook to plug back in.
	if os.Getenv("AXON_BROTHER") != "1" || !brother {
		return servers, hints
	}
	// Brother is attached whenever it is reachable; the council switch
	// only decides whether council comes with it.
	cwd, _ := os.Getwd()
	srv := browser.DiscoverMentorServer(cwd)
	switch {
	case srv == nil:
	case judge && mentorEnabled(prefs):
		attach(srv, agentEnv)
		hints += team
	default:
		attach(srv, agentEnv, "AXON_COUNCIL=0")
		hints += browser.BrotherOnlyHint
	}
	return servers, hints
}

func mentorEnabled(prefs modelPrefs) bool { return browser.MentorEnabled(prefs.Mentor) }

// whereHint tells the model where each enabled tool runs. It only mentions
// capabilities the agent's manifest actually allows (e.g. removing `shell`
// removes every mention of bash and Shell).
func whereHint(wd string, envs *client.Envs, m *axon.Manifest) string {
	hasShell := m == nil || m.HasTool("shell") || m.HasTool("bash")
	hasFiles := m == nil || m.HasTool("read") || m.HasTool("read_file") || m.HasTool("edit") ||
		m.HasTool("write") || m.HasTool("write_file") || m.HasTool("grep") || m.HasTool("glob")
	hasShot := m == nil || m.HasTool("screenshot")
	hasDevices := m == nil || m.HasTool("devices")
	if !hasShell && !hasFiles && !hasShot && !hasDevices {
		return ""
	}

	host, _ := os.Hostname()
	if wd == "" {
		wd, _ = os.Getwd()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	var self client.Status
	var others []client.Status
	if hasDevices && envs != nil {
		if st, ok := envs.Self(ctx); ok {
			self, host = st, st.Name
		}
		for _, st := range envs.Discover(ctx) {
			if st.Name != self.Name {
				others = append(others, st)
			}
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n\nWhere things run:\n- You are on %s (%s). Your folder is %s.", host, runtime.GOOS, wd)
	var local []string
	if hasShell {
		local = append(local, "bash")
	}
	if hasFiles {
		local = append(local, "file tools")
	}
	if hasShot {
		local = append(local, "screenshot")
	}
	if len(local) > 0 {
		var joined string
		switch len(local) {
		case 1:
			joined = local[0]
		case 2:
			joined = local[0] + " and " + local[1]
		default:
			joined = strings.Join(local[:len(local)-1], ", ") + " and " + local[len(local)-1]
		}
		fmt.Fprintf(&b, "\n- %s run here.", joined)
		if hasShot {
			b.WriteString(" screenshot can open this machine's localhost.")
		}
	}
	if hasShell && runtime.GOOS == "windows" {
		// The exec tool prefers Git Bash and falls back to PowerShell; telling
		// the model the wrong one made it write oracles that could not run.
		fmt.Fprintf(&b, "\n- Shell: %s. Use python, not python3.", axon.ShellName())
	}
	for _, st := range others {
		fmt.Fprintf(&b, "\n- Machine %q (%s) has %s. Its folder is %s. Run commands there with env_exec env=%q.", st.Name, st.OS, strings.Join(st.Has, ", "), st.Folder, st.Name)
		if st.Mount != "" {
			fmt.Fprintf(&b, " It sees this workspace at %s.", st.Mount)
		}
	}
	if len(others) > 0 {
		b.WriteString("\n- The workspace is shared: env_exec runs in the same project files there, and what it writes is here when it returns. Never copy project files between machines; env_put and env_fetch are only for files outside the workspace.")
	}
	if hasShot || hasShell {
		b.WriteString(browser.ChromeLines(ctx, host))
	}
	return b.String()
}

// fanOut combines event sinks into the single func axon.Config.OnEvent
// accepts. Every sink sees every event, in order, on the same goroutine —
// that goroutine is always the turn's own, so none of them may block.
func fanOut(sinks ...func(context.Context, axon.Event)) func(context.Context, axon.Event) {
	return func(ctx context.Context, e axon.Event) {
		for _, sink := range sinks {
			sink(ctx, e)
		}
	}
}

// maxIterationsOnce bounds how many model calls a single non-interactive run
// may make.
//
// Interactive sessions are deliberately unbounded: a human is watching and
// Ctrl-C ends a turn that has lost its way. -prompt has neither. Without a
// bound, a model that keeps calling tools and never answers spends the user's
// budget until something else kills the process, which is the failure mode
// axon.Config.MaxIterations exists to prevent and which every unattended
// embedder is told to guard against.
//
// The number is chosen to be far above any real task — traced runs of a
// multi-file feature settle around a dozen calls — so reaching it means the
// loop is stuck, not that the work was large. Counted browser goals ("apply
// to 20") legitimately need ~8 calls per item, so the default leaves room for
// them; AXON_MAX_ITERATIONS overrides it.
var maxIterationsOnce = maxIterationsFromEnv()

func maxIterationsFromEnv() int {
	for _, k := range []string{"AXON_MAX_ITERATIONS"} {
		var n int
		if _, err := fmt.Sscanf(os.Getenv(k), "%d", &n); err == nil && n > 0 {
			return n
		}
	}
	return 400
}
