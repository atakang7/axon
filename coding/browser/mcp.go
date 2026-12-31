package browser

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/extension"
)

// EmbeddedMentorBridge holds the bridge script and its modules (nil in tests
// that need none).
var EmbeddedMentorBridge fs.FS = extension.MentorBridge

// bridgeEntry is the script node runs; its modules sit in mentor-bridge/ beside it.
const bridgeEntry = "mentor-bridge.cjs"

// Executable resolves the running binary path (overridden in tests).
var Executable = os.Executable

const SystemHint = "\n- Chrome is the user's own browser."

// Hint is empty: ChromeLines, inside whereHint, names each Chrome.
func Hint() string { return "" }

// ChromeLines asks each Chrome hub who it is, so the model reads the real
// machine name and knows whose localhost it can open.
func ChromeLines(ctx context.Context, self string) string {
	hub := remoteChromeHub()
	if hub == "" {
		if findChromeExecutable() == "" {
			return ""
		}
		hub = "pc=local"
	}
	var b strings.Builder
	for _, e := range strings.Split(hub, ",") {
		name, addr, ok := strings.Cut(strings.TrimSpace(e), "=")
		if !ok {
			continue
		}
		local := addr == "local" || strings.HasPrefix(addr, "127.") || strings.HasPrefix(addr, "localhost")
		if addr == "local" {
			addr = "127.0.0.1:" + envOr("AXON_CHROME_HUB_PORT", "19335")
		}
		machine := hubName(ctx, addr)
		if machine != "" && strings.EqualFold(machine, self) {
			local = true
		}
		on := ""
		if machine != "" {
			on = " It runs on " + machine + "."
		}
		where := "It is on another machine, so it cannot open this machine's localhost."
		if local {
			where = "It is on this machine, so it can open this machine's localhost."
		}
		fmt.Fprintf(&b, "\n- Chrome %q: open it with new_page browser=%q.%s %s", name, name, on, where)
	}
	return b.String()
}

// hubName is the name a Chrome hub reports at /status, or "" if it does not answer.
func hubName(ctx context.Context, addr string) string {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://"+addr+"/status", nil)
	if err != nil {
		return ""
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return ""
	}
	defer res.Body.Close()
	var st struct{ Name string }
	if json.NewDecoder(res.Body).Decode(&st) != nil {
		return ""
	}
	return st.Name
}

func MentorSystemHint(maximizer bool) string {
	modeTag := ""
	if maximizer {
		modeTag = "\n[MAXIMIZER_MODE=ON] Strict Council mode is ON: consult `council` both to lock direction upfront and to sanity-check every file-changing run before finishing."
	}
	return "\n\n# brother and council: how to call them\n" +
		"`delegate_file` has brother write a hard file whole; `brother` (ChatGPT = the user) locks the quality bar and taste of visual or open-ended work; `council` (Claude + Gemini, ~15s soft target, $0, in Chrome's 'Axon · Council' tab group) handles high-stakes reasoning, hard bug diagnosis, and visual correctness; `direction_checkpoint` publishes milestones. Follow the routes in the team rules above. You own the task: check your own screenshots and fix what is plainly broken; brother sets direction and gives the final YES." + modeTag + "\n" +
		"- `brother` keeps one chat for the whole task: send the user's words verbatim, take back the locked quality bar, plan, and done-check, and show it screenshots; its YES / NOT YET is the user's. Every few changes the runtime itself asks it for the one ideal to drive now and pins that sentence on every request: it outranks everything else, so drive each change toward it.\n" +
		"- `council` with `continue_thread: false` (default) opens fresh chats for independent high-stakes questions; `continue_thread: true` keeps one thread for a larger build. Keep your prompt under 100 words plus the code or output it must see. With screenshots it judges whether it works and meets the quality bar (PASS / FAIL), never taste.\n" +
		"- For visual work, done = council PASS and brother YES. Their answers are decisions, not suggestions: execute them; when they conflict, brother wins on what to build, council on whether it works. Inspect a `pageId` with browser tools only when a call failed.\n"
}

// BrotherOnlyHint is the brother guidance when council is switched off.
const BrotherOnlyHint = "\n\n# brother: how to call him\n" +
	"`brother` (ChatGPT = the user) locks the quality bar and taste of visual or open-ended work; `delegate_file` has him write a hard file whole. " +
	"He keeps one chat for the whole task: send the user's words verbatim, take back the bar, plan and done-check, and show him screenshots; his YES / NOT YET is the user's. Council is off: there is no council tool.\n"

func FindBridgeScript() string { return findBridgeScript() }

func findBridgeScript() string {
	if custom := strings.TrimSpace(os.Getenv("AXON_BRIDGE_SCRIPT")); custom != "" {
		if fi, err := os.Stat(custom); err == nil && !fi.IsDir() {
			return custom
		}
	}
	if installed := installBridge(); installed != "" {
		return installed
	}
	if dir := config.UserDir(); dir != "" {
		p := filepath.Join(dir, bridgeEntry)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	if exe, err := Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), bridgeEntry)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// installBridge writes the embedded bridge to the user dir, so brother and
// council work without VS Code and follow the binary when it updates. It
// returns the entry script, or "" when there is nothing to install or nowhere
// to write. The entry goes last: until then the old one keeps working.
func installBridge() string {
	if EmbeddedMentorBridge == nil {
		return ""
	}
	dir := config.UserDir()
	if dir == "" {
		dir = os.TempDir()
	}
	modules, err := fs.Glob(EmbeddedMentorBridge, "mentor-bridge/*.cjs")
	if err != nil {
		return ""
	}
	for _, name := range append(modules, bridgeEntry) {
		if err := installFile(dir, name); err != nil {
			return ""
		}
	}
	return filepath.Join(dir, bridgeEntry)
}

func installFile(dir, name string) error {
	content, err := fs.ReadFile(EmbeddedMentorBridge, name)
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, filepath.FromSlash(name))
	if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, content) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, content, 0o644)
}

func MentorEnabled(pref *bool) bool {
	if discoverMentorServer("") == nil {
		return false
	}
	if v := strings.TrimSpace(strings.ToLower(os.Getenv("AXON_MENTOR"))); v != "" {
		return v == "1" || v == "true" || v == "on" || v == "yes"
	}
	if pref != nil {
		return *pref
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

// DiscoverMentorServer returns the MCP server config for brother/council.
func DiscoverMentorServer(sessionKey string) *config.MCPServer {
	return discoverMentorServer(sessionKey)
}

// Enabled reports whether Chrome Tab-Group MCP tools should be attached.
func Enabled(pref *bool) bool {
	if PickServer() == nil {
		return false
	}
	if pref != nil {
		return *pref
	}
	return true
}

func HasConfiguredBrowserMCP(servers []config.MCPServer) bool {
	for _, s := range servers {
		joined := strings.ToLower(s.Command + " " + strings.Join(s.Args, " "))
		if strings.Contains(joined, "chrome-devtools") || strings.Contains(joined, "playwright") || strings.Contains(joined, "puppeteer") {
			return true
		}
	}
	return false
}

// DiscoverServer connects to the user's EXISTING Chrome via the Axon Browser Bridge extension.
func DiscoverServer() *config.MCPServer { return discoverBrowserServer() }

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

// MacChromePath is where Chrome installs on macOS; a variable for tests.
var MacChromePath = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"

func findChromeExecutable() string { return FindChromeFor(runtime.GOOS) }

func FindChromeFor(goos string) string {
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
		if _, err := os.Stat(MacChromePath); err == nil {
			return MacChromePath
		}
	}
	for _, bin := range []string{"google-chrome", "google-chrome-stable", "chrome", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(bin); err == nil {
			return p
		}
	}
	return ""
}

// HasConfiguredMentorMCP reports whether the config already starts the mentor
// bridge (evals do), so it is not started a second time.
func HasConfiguredMentorMCP(servers []config.MCPServer) bool {
	for _, s := range servers {
		if strings.Contains(strings.ToLower(s.Command+" "+strings.Join(s.Args, " ")), "mentor-bridge") {
			return true
		}
	}
	return false
}

// NewAgentTag is the per-agent id the bridge owns and labels Chrome tabs by.
func NewAgentTag() string {
	b := make([]byte, 3)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error (Go 1.24+)
	return hex.EncodeToString(b)
}

func envOr(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}
