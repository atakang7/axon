package main

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/atakang7/axon/v2/internal/config"
)

//go:embed mentor-bridge.cjs
var embeddedMentorBridge []byte

const browserSystemHint = "\n\n# Browser tools (Chrome Tab Group)\n" +
	"Connected to the user's signed-in Chrome in an isolated Axon Tab Group (`new_page`, `navigate_page`, `take_snapshot`, `take_screenshot`, `click`, `fill`, `fill_form`, `form_autopilot`, `batch`, `evaluate_script`, `list_console_messages`, `list_network_requests`, etc.).\n" +
	"- For website tasks (reading mail, posting, filling web forms): go straight to the most specific URL, work in ONE tab, act on visible labels, use `form_autopilot` once for multi-field forms, and use `batch` for multi-step flows. Action results already report what changed — do not follow every action with extra snapshots/reloads.\n" +
	"- For local web-app development & verification: ALWAYS use the built-in `screenshot` tool (headless Chrome, auto-serves local files, works even if Chrome extension is disconnected) — never call `navigate_page` to reload a local dev server."

// browserHint is the browser part of the system prompt, plus how to choose when there are two Chromes.
func browserHint() string {
	if !strings.Contains(remoteChromeHub(), ",") {
		return browserSystemHint
	}
	return strings.Replace(browserSystemHint, "the user's signed-in Chrome in an isolated", "two Chromes, the user's signed-in one (`pc`) and a development one (`lab`), each in an isolated", 1) + "\n" +
		"- Pick the Chrome with `browser` on every `new_page`: `pc` is the user's own, signed in, and where they are active; `lab` is a separate one for development. " +
		"Use `lab` for development work: opening, checking or debugging any site the user makes, changed or deployed, live ones included (\"I changed my site, check it\" is `lab`), and whenever the user says lab. Use `pc` for everything else, and whenever the user names it or the task needs their accounts. " +
		"`lab` runs on another machine, so it cannot open this machine's localhost. If the one you need is not reachable, say so instead of quietly using the other."
}

func mentorSystemHint(prefs modelPrefs) string {
	modeTag := ""
	if prefs.Maximizer {
		modeTag = "\n[MAXIMIZER_MODE=ON] Strict Council mode is ON: consult `council` both to lock direction upfront and to sanity-check every file-changing run before finishing."
	}
	return "\n\n# brother and council: how to call them\n" +
		"`delegate_file` has brother write a hard file whole; `brother` (ChatGPT = the user) locks the quality bar and taste of visual or open-ended work; `council` (Claude + Gemini, ~15s soft target, $0, in Chrome's 'Axon · Council' tab group) handles high-stakes reasoning, hard bug diagnosis, and visual correctness; `direction_checkpoint` publishes milestones. Follow the routes in the team rules above. You own the task: check your own screenshots and fix what is plainly broken; brother sets direction and gives the final YES." + modeTag + "\n" +
		"- `brother` keeps one chat for the whole task: send the user's words verbatim, take back the locked quality bar, plan, and done-check, and show it screenshots; its YES / NOT YET is the user's. Every few changes the runtime itself asks it for the one ideal to drive now and pins that sentence on every request: it outranks everything else, so drive each change toward it.\n" +
		"- `council` with `continue_thread: false` (default) opens fresh chats for independent high-stakes questions; `continue_thread: true` keeps one thread for a larger build. Keep your prompt under 100 words plus the code or output it must see. With screenshots it judges whether it works and meets the quality bar (PASS / FAIL), never taste.\n" +
		"- For visual work, done = council PASS and brother YES. Their answers are decisions, not suggestions: execute them; when they conflict, brother wins on what to build, council on whether it works. Inspect a `pageId` with browser tools only when a call failed.\n"
}

// brotherOnlyHint is the brother guidance when council is switched off.
const brotherOnlyHint = "\n\n# brother: how to call him\n" +
	"`brother` (ChatGPT = the user) locks the quality bar and taste of visual or open-ended work; `delegate_file` has him write a hard file whole. " +
	"He keeps one chat for the whole task: send the user's words verbatim, take back the bar, plan and done-check, and show him screenshots; his YES / NOT YET is the user's. Council is off: there is no council tool.\n"

func findBridgeScript() string {
	if custom := strings.TrimSpace(os.Getenv("AXON_BRIDGE_SCRIPT")); custom != "" {
		if fi, err := os.Stat(custom); err == nil && !fi.IsDir() {
			return custom
		}
	}
	// Axon embeds mentor-bridge.cjs directly so brother/council work standalone
	// without depending on VS Code, and auto-syncs whenever the binary updates.
	if len(embeddedMentorBridge) > 0 {
		dstDir := config.UserDir()
		if dstDir == "" {
			dstDir = os.TempDir()
		}
		dst := filepath.Join(dstDir, "mentor-bridge.cjs")
		if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, embeddedMentorBridge) {
			return dst
		}
		if err := os.MkdirAll(dstDir, 0o755); err == nil {
			if err := os.WriteFile(dst, embeddedMentorBridge, 0o644); err == nil {
				return dst
			}
		}
	}
	if dir := config.UserDir(); dir != "" {
		p := filepath.Join(dir, "mentor-bridge.cjs")
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	if exe, err := executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "mentor-bridge.cjs")
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

func mentorEnabled(prefs modelPrefs) bool {
	if discoverMentorServer("") == nil {
		return false
	}
	if v := strings.TrimSpace(strings.ToLower(os.Getenv("AXON_MENTOR"))); v != "" {
		return v == "1" || v == "true" || v == "on" || v == "yes"
	}
	if prefs.Mentor != nil {
		return *prefs.Mentor
	}
	return true
}

// remoteChromeHub lists the Chromes axon may use, default first: "pc=host:port,lab=host:port", where
// "pc=local" is this machine's own. With it set, a machine without Chrome (a lab container) can still
// drive a browser, and with two or more the agent picks one per page.
func remoteChromeHub() string { return strings.TrimSpace(os.Getenv("AXON_CHROME_HUB")) }

// withChromeHub passes the browser settings through: the bridge runs with an
// isolated environment, so without this it sees only this machine's Chrome.
func withChromeHub(env []string) []string {
	for _, k := range []string{"AXON_CHROME_HUB", "AXON_HUB_NAME", "AXON_CHROME_CDP", "AXON_BROWSER_BUDGET"} {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func discoverMentorServer(sessionKey string) *config.MCPServer {
	if remoteChromeHub() == "" && findChromeExecutable() == "" {
		return nil
	}
	nodePath, err := exec.LookPath("node")
	if err != nil {
		return nil
	}
	script := findBridgeScript()
	if script == "" {
		return nil
	}
	var env []string
	if sessionKey != "" {
		env = append(env, "AXON_SESSION_KEY="+sessionKey)
	}
	return &config.MCPServer{
		Command:    nodePath,
		Args:       []string{script, "--mode=mentor"},
		Env:        withChromeHub(env),
		IsolateEnv: true,
	}
}

// browserEnabled reports whether Chrome Tab-Group MCP tools should be attached.
func browserEnabled(prefs modelPrefs) bool {
	if pickBrowserServer() == nil {
		return false
	}
	if prefs.Browser != nil {
		return *prefs.Browser
	}
	return true
}

func hasConfiguredBrowserMCP(servers []config.MCPServer) bool {
	for _, s := range servers {
		joined := strings.ToLower(s.Command + " " + strings.Join(s.Args, " "))
		if strings.Contains(joined, "chrome-devtools") || strings.Contains(joined, "playwright") || strings.Contains(joined, "puppeteer") {
			return true
		}
	}
	return false
}

// discoverBrowserServer connects to the user's EXISTING Chrome via the Axon
// Browser Bridge extension and isolated Chrome Tab Groups:
//   - Never spawns a separate automated/test Chrome instance
//   - Never requires chrome://inspect/#remote-debugging
//   - IsolateEnv: true strips all Axon API keys, OAuth tokens, and .env secrets
func discoverBrowserServer() *config.MCPServer {
	if remoteChromeHub() == "" && findChromeExecutable() == "" {
		return nil
	}
	nodePath, err := exec.LookPath("node")
	if err != nil {
		return nil
	}
	script := findBridgeScript()
	if script == "" {
		return nil
	}
	cwd, _ := os.Getwd()
	var env []string
	if cwd != "" {
		env = append(env, "AXON_SESSION_KEY="+cwd, "AXON_GROUP_NAME="+filepath.Base(cwd))
	}
	return &config.MCPServer{
		Command:    nodePath,
		Args:       []string{script, "--mode=browser"},
		Env:        withChromeHub(env),
		IsolateEnv: true,
	}
}

// macChromePath is where Chrome installs on macOS; a variable for tests.
var macChromePath = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"

func findChromeExecutable() string { return findChromeFor(runtime.GOOS) }

func findChromeFor(goos string) string {
	if goos == "windows" {
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
			base := os.Getenv(env)
			if base == "" {
				continue
			}
			p := filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe")
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return p
			}
		}
	}
	if goos == "darwin" {
		if _, err := os.Stat(macChromePath); err == nil {
			return macChromePath
		}
	}
	for _, bin := range []string{"google-chrome", "google-chrome-stable", "chrome", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(bin); err == nil {
			return p
		}
	}
	return ""
}

// hasConfiguredMentorMCP reports whether the config already starts the mentor
// bridge (evals do), so it is not started a second time.
func hasConfiguredMentorMCP(servers []config.MCPServer) bool {
	for _, s := range servers {
		if strings.Contains(strings.ToLower(s.Command+" "+strings.Join(s.Args, " ")), "mentor-bridge") {
			return true
		}
	}
	return false
}

// newAgentTag is the per-agent id the bridge owns and labels Chrome tabs by.
func newAgentTag() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error (Go 1.24+)
	return hex.EncodeToString(b)
}
