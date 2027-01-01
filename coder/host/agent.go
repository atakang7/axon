package host

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/coder/browser"
	"github.com/atakang7/axon/v2/coder/config"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/presence"
	devicetools "github.com/atakang7/axon/v2/daemon/tools"
	"github.com/atakang7/axon/v2/plug/sandbox"
	axon "github.com/atakang7/axon/v2/runtime"
)

// Announce makes one agent visible to the user's other machines.
var Announce = func(name string) func(axon.Activity) { return presence.Announce(client.As(node.Agent, name)) }

// NewAgent constructs the runtime from the resolved manifest. Every mode goes
// through here so they cannot drift into configuring the agent differently.
func NewAgent(l Launch, onEvent func(context.Context, axon.Event), maxIterations int) (*axon.Agent, error) {
	wd := l.Cwd
	if wd == "" {
		wd, _ = os.Getwd()
	}

	m, isCoder, err := l.manifest()
	if err != nil {
		return nil, err
	}
	// Work on a shallow copy so prompt augmentation never mutates l.manifest.
	mCopy := *m
	var runner axon.CommandRunner
	var allow func(path string, write bool) error
	started := false
	if mCopy.Sandbox != nil {
		room, folder, err := openManifestSandbox(&mCopy, wd)
		if err != nil {
			return nil, err
		}
		defer func() {
			if !started {
				_ = room.Close()
			}
		}()
		runner, wd, allow = room, folder, room.AllowPath
		if l.Cwd != "" {
			l.Cwd = folder
		}
	}
	var envs *client.Envs
	if mCopy.HasTool("devices") {
		if envs = discoverEnvs(mCopy.Name, wd); envs != nil {
			envs.Allow = allow
		}
	}
	mCopy.Instructions = mCopy.Instructions + whereHint(wd, envs, &mCopy)

	var servers []axon.MCPServer
	if isCoder {
		var hints string
		servers, hints = toolServers(l.Cfg.MCPServers, mCopy.HasTool("brother"), mCopy.HasTool("judge"))
		mCopy.Instructions += hints
	}

	agent, err := axon.NewFromManifest(&mCopy, axon.ManifestOptions{
		Version:       Version,
		Model:         l.Model,
		Approve:       askTheDaemon(mCopy.Name, wd),
		Runner:        runner,
		ResultNote:    modeResultNote,
		ToolBundles:   map[string][]axon.Tool{"devices": devicetools.Tools(envs)},
		MCPServers:    servers,
		OnEvent:       onEvent,
		OnActivity:    l.watched(Announce(mCopy.Name)),
		Settings:      withRecords(l.Settings),
		Fresh:         l.Fresh,
		Pruner:        l.Side.pruner,
		Explorers:     l.Side.explorers,
		MaxIterations: maxIterations,
		// The same model that answers turns also names them. A title request
		// is one cheap, tool-free call on turn 1; a dedicated model is not
		// worth a second config knob. If the call fails, axon falls back to
		// the deterministic truncation, so this can never break a turn.
		TitleModel: l.Model,
	})
	if err != nil {
		return nil, err
	}
	started = true // the agent closes its room from here on
	if l.Cwd != "" {
		if _, err := agent.Cd(l.Cwd); err != nil {
			agent.Close()
			return nil, err
		}
	}
	if path := agent.Traces(); path != "" {
		fmt.Fprintf(os.Stderr, "axon: trace: %s\n", path)
	}
	return agent, nil
}

// manifest is the agent this launch runs: its own, or the built-in Coder.
func (l Launch) manifest() (m *axon.Manifest, isCoder bool, err error) {
	if l.Manifest != nil {
		return l.Manifest, l.IsCoder, nil
	}
	m, err = axon.LoadManifestFS(config.CoderFS, "coder/axon.yaml")
	if err == nil && l.Cfg.SystemPrompt != "" {
		m.Instructions = l.Cfg.SystemPrompt
	}
	return m, true, err
}

// watched tells both announce and l.Watch what the agent is doing.
func (l Launch) watched(announce func(axon.Activity)) func(axon.Activity) {
	if announce == nil || l.Watch == nil {
		if announce == nil {
			return l.Watch
		}
		return announce
	}
	return func(a axon.Activity) {
		announce(a)
		l.Watch(a)
	}
}

// Sessions opens the store this launch's sessions live in. It is nil when they
// are not saved.
func (l Launch) Sessions() (axon.SessionStore, error) {
	m, _, err := l.manifest()
	if err != nil {
		return nil, err
	}
	return axon.SessionsOf(m, withRecords(l.Settings))
}

// yours are the files only the user changes: what the agent is, and what git
// runs by itself outside the sandbox. In a copy the agent may propose even
// those, for its work comes home as a branch.
func yours(m *axon.Manifest, wd string, isCopy bool) []string {
	var files []string
	for _, f := range m.Files {
		if abs, err := filepath.Abs(f); err == nil {
			files = append(files, abs)
		}
	}
	if isCopy {
		return files
	}
	files = append(files, filepath.Join(wd, "axon.yaml")) // also before there is one
	git := filepath.Join(wd, ".git")
	if info, err := os.Lstat(git); err == nil && !info.IsDir() {
		return append(files, git)
	}
	return append(files, filepath.Join(git, "hooks"), filepath.Join(git, "config"))
}

// openManifestSandbox opens the room an agent's axon.yaml describes, and says
// which folder the agent works in: wd, or its own copy of that project.
func openManifestSandbox(m *axon.Manifest, wd string) (*sandbox.Room, string, error) {
	sb := m.Sandbox
	if !sb.Outside && !sb.Screen && m.HasTool("screenshot") {
		return nil, "", errors.New("screenshot needs a screen and the sandbox has none: turn the tool off, or set sandbox.screen: on")
	}
	var own *sandbox.Copy
	if sb.Copy {
		cache, err := os.UserCacheDir()
		if err != nil {
			return nil, "", err
		}
		if own, err = sandbox.NewCopy(wd, filepath.Join(cache, "axon", "copies"), m.Name); err != nil {
			return nil, "", err
		}
		own.Said = func(s string) { fmt.Fprintln(os.Stderr, "axon: "+s) }
		wd = own.Dir
	}
	if real, err := filepath.EvalSymlinks(wd); err == nil {
		wd = real // the name the room knows the folder by
	}
	var grants []sandbox.FolderGrant
	var shut []string
	named := false // the project is in the room unless the file says otherwise
	for k, mode := range sb.Folders {
		path := k
		if k == "project" || k == "." {
			path = wd
		} else if !filepath.IsAbs(k) {
			path = filepath.Join(wd, k)
		}
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real // one folder may be written under two names
		}
		named = named || filepath.Clean(path) == wd
		if mode == "off" {
			shut = append(shut, filepath.Clean(path))
			continue
		}
		grants = append(grants, sandbox.FolderGrant{Path: path, Write: mode == "write"})
	}
	if !named && !sb.Outside {
		grants = append(grants, sandbox.FolderGrant{Path: wd, Write: true})
	}
	for _, s := range shut {
		for _, g := range grants {
			if rel, err := filepath.Rel(g.Path, s); err == nil && filepath.IsLocal(rel) {
				return nil, "", fmt.Errorf("sandbox.folders: %s lies inside %s, which is open, so it cannot be off: keep it outside that folder", s, g.Path)
			}
		}
	}
	slow := time.AfterFunc(2*time.Second, func() {
		fmt.Fprintln(os.Stderr, "axon: first time in this folder, so letting the sandbox into every file (up to a minute for a very big one)")
	})
	defer slow.Stop()
	room, err := sandbox.Open(sandbox.Config{
		Name:     m.Name,
		Copy:     own,
		Folders:  grants,
		Locked:   yours(m, wd, own != nil),
		Internet: sb.InternetAllowed(),
		Outside:  sb.Outside,
	})
	if err != nil && own != nil {
		_ = os.RemoveAll(own.Dir) // a fresh clone: nobody has worked in it yet
	}
	return room, wd, err
}

// discoverEnvs finds the daemons this agent can reach from wd, returning nil
// when none answer (or AXON_ENVS=off).
func discoverEnvs(agent, wd string) *client.Envs {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return client.Find(ctx, client.As(node.Agent, agent), wd)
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
	prefs := LoadModelPrefs()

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
	case judge && MentorEnabled(prefs):
		attach(srv, agentEnv)
		hints += team
	default:
		attach(srv, agentEnv, "AXON_COUNCIL=0")
		hints += browser.BrotherOnlyHint
	}
	return servers, hints
}

func MentorEnabled(prefs ModelPrefs) bool { return browser.MentorEnabled(prefs.Mentor) }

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
	if m != nil && m.Sandbox != nil && !m.Sandbox.Outside {
		b.WriteString(roomHint(m.Sandbox, len(others) > 0))
	}
	if hasShell && runtime.GOOS == "windows" {
		// The exec tool prefers Git Bash and falls back to PowerShell; telling
		// the model the wrong one made it write oracles that could not run.
		shell := axon.ShellName()
		if m != nil && m.Sandbox != nil && !m.Sandbox.Outside {
			shell = "PowerShell" // Git Bash cannot start inside the Windows room
		}
		fmt.Fprintf(&b, "\n- Shell: %s. Use python, not python3.", shell)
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

// roomHint tells the model what its sandbox lets it do, so that it neither
// promises what it cannot do nor looks for a way around a refusal.
func roomHint(sb *axon.ManifestSandbox, others bool) string {
	project := "write"
	if sb.Copy {
		project = "write; it is your own copy, and your work reaches the user as a git branch"
	}
	var folders []string
	for k, mode := range sb.Folders {
		if k == "project" || k == "." {
			if mode != "write" {
				project = mode
			}
		} else if mode != "off" {
			folders = append(folders, k+" ("+mode+")")
		}
	}
	slices.Sort(folders)
	folders = append([]string{"your folder (" + project + ")"}, folders...)
	net := "You have internet."
	if !sb.InternetAllowed() {
		net = "You have no internet."
	}
	s := "\n- You are in a sandbox. Open to you here: " + strings.Join(folders, ", ") +
		". Every other file of the user is closed to all your tools"
	if others {
		s += ", env_put and env_fetch too"
	}
	s += ". " + net + " Only the user changes axon.yaml, your instructions, and git's hooks and config."
	if others {
		s += "\n- Another machine may ask a person there before it does what you want; that can take minutes."
	}
	return s + "\n- A refusal is the user's answer: say what was refused and what you need, and carry on with the rest."
}

// MaxIterationsOnce bounds how many model calls a single non-interactive run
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
var MaxIterationsOnce = maxIterationsFromEnv()

func maxIterationsFromEnv() int {
	for _, k := range []string{"AXON_MAX_ITERATIONS"} {
		var n int
		if _, err := fmt.Sscanf(os.Getenv(k), "%d", &n); err == nil && n > 0 {
			return n
		}
	}
	return 400
}
