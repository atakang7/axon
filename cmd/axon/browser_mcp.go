package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/atakang7/axon/v2/internal/config"
)

const browserSystemHint = "\n\nYou have Chrome browser tools connected to the user's existing Google Chrome via the Cortex Browser Bridge extension inside an isolated Chrome Tab Group (zero separate test Chrome, zero remote-debugging banner, zero Cortex API keys, and zero access to personal tabs outside Cortex's Tab Group): `new_page`, `navigate_page`, `list_pages`, `select_page`, `close_page`, `take_snapshot` (assigns `[e1]`, `[e2]` UIDs), `take_screenshot`, `click`, `hover`, `fill`, `fill_form`, `type_text`, `press_key`, `wait_for`, `evaluate_script`, `list_console_messages`, `list_network_requests`. (Never manually surf chatgpt.com, claude.ai, or gemini.google.com — always use the `council` tool instead.)" +
	"\n\n# Browser: fast and aggressive\n" +
	"FORMS (applications, sign-ups, checkouts, any site): the ONLY correct tool is `form_autopilot`: as soon as the form page is open, call it with ALL answers + files; never fill_form screen by screen.\n" +
	"You are a speed operator. Act, do not inspect. Typical task: 3-8 calls, under 60s. Spend calls on progress, never on re-checking. Your budget is whatever the clock meter says; until it warns \"calls left\", you have room. Long tasks (sign-ups, multi-page forms) are normal: keep going until the goal shows its confirmation.\n" +
	"- Go straight to the most specific URL you can guess (search URLs, /wiki/Name, deep links). Skip home pages.\n" +
	"- Action results already include what changed and usually the new page: never follow an action with take_snapshot, screenshot, reload or list_pages \"to check\".\n" +
	"- Act on visible labels (button or field text) — no snapshot needed when you know the label. Batch: open several pages before reading them.\n" +
	"- The page's own message (toast, alert, \"Message sent\", \"Saved\") is final proof. Once each requested step shows its message, STOP and answer. Never verify persistence, never read site source, app.js, view-source, network logs, or curl.\n" +
	"- If an error message appears, fix the input once from that message and retry. If a fact is not on the page, write \"unconfirmed\" and finish.\n" +
	"- Prefer URLs that carry the task (search queries, prefilled form/compose parameters, direct item paths) over clicking through menus.\n" +
	"- Every action result says what changed (screen, progress, new controls, PAGE SHOWS ERRORS with the field). Read it and act on it; it is the truth about the screen.\n" +
	"- Choice questions: snapshot lists each option as radio/checkbox \"Option\" in \"Question\"; answer ALL of them in ONE fill_form with {uid: option uid, value: \"true\"} per chosen option. Answer every required question in one pass from the user facts; pick the honest closest option.\n" +
	"- When the user authorized the action (send, submit, apply, buy), finish it. Do not stop to ask for a go-ahead the user already gave.\n" +
	"- Counted goals (\"apply to 20\", \"collect 50\"): loop until the count is met or the clock says stop; skip any item that breaks and take the next; never stop midway to ask whether to continue. You have NO call limit except the clock meter: stop only when it says \"calls left\" or BUDGET SPENT.\n" +
	"- Old tool results get cleared on long tasks: right after reading an input file (CV, brief), restate the facts you will reuse (name, contacts, years, skills, education, location, salary) in your own message, and work from that.\n" +
	"- Tabs are shared with the user: work in ONE tab (navigate_page in it); new_page only when you truly need two pages at once. Never spend a call on cleanup: when you finish, every tab except the last one closes by itself.\n" +
	"- Dropdowns, comboboxes, autocompletes and multiselects go in the SAME fill_form: {uid: field label or uid, value: option text}; it opens, searches, picks and verifies. Never click options one by one, never probe them with evaluate_script.\n" +
	"- Think ahead: every model turn costs seconds, a browser action costs milliseconds. In your FIRST turn, call in parallel everything you can (open the page, read input files).\n" +
	"- Forms and applications (any site): once the form is open, call `form_autopilot` ONCE with ALL answers drafted from the user facts plus files; it runs every screen to the confirmation. If it returns NEED ANSWERS / errors, call it again with just those answers. Use fill_form/click only for what autopilot hands back.\n" +
	"- Other multi-step flows: one `batch` per screen [fill_form, upload_file, click]. Chain predictable steps (navigate + click + fill).\n" +
	"- PAGE SHOWS ERRORS: fix only those fields, in the same batch as the retry click. Already-filled fields: leave them. Read each input file once; a PDF in ONE bash call: `pdftotext -layout \"<path>\" -`, in the same turn as opening the page.\n" +
	"- Answer in 1-3 lines quoting the page messages. No cleanup reports, no tab-closing chatter.\n"

func mentorSystemHint(prefs modelPrefs) string {
	modeTag := ""
	if prefs.Maximizer {
		modeTag = "\n[MAXIMIZER_MODE=ON] Strict Council mode is ON: consult `council` both to lock direction upfront and to sanity-check every file-changing run before finishing."
	}
	return "\n\n# Frontier Council Protocol (`council` — 3 Brothers in Parallel)\n" +
		"You are the main driver and sovereign decision-maker, paired with `council` (which queries ChatGPT + Claude + Gemini Web simultaneously in ~8s at $0 marginal cost inside Chrome's 'Cortex · Council' Tab Group) and `direction_checkpoint`." + modeTag + "\n" +
		"- **When to Call `council` (Collapse Optionality -> Determinism)**:\n" +
		"  - Skip `council` ONLY on trivial, mechanical tasks where the change is obvious and deterministic.\n" +
		"  - **Always call `council` whenever a task is non-trivial, big, or enters subjective / high-optionality space** (multiple plausible architectures, UX/design tradeoffs, subtle edge cases, or >=2 failed checks). Consulting your 3 brothers early turns subjective guesswork into crisp, deterministic execution.\n" +
		"- **Two Ways to Use `council` — Disposable Judges vs. Long-Context Iterative Threads**:\n" +
		"  1. **Temporary / Disposable Judges (`continue_thread: false`, default)**: Opens a fresh, clean chat on all 3 sites every call so old context never pollutes independent questions, quick gut-checks, or fresh bug hunts.\n" +
		"  2. **Long-Context Iterative Threads (`continue_thread: true`)**: Keeps the exact same ongoing conversation open across turns on a larger project — e.g., lock architecture & invariants upfront, check in mid-build with diffs/obstacles, debate counter-arguments back-and-forth, and run final verification against the full accumulated thread context.\n" +
		"- **Write Targeted, Custom-Shaped Prompts (Fast & Condensed)**:\n" +
		"  - `council` automatically appends `\"Answer in 3 strong sentences, condense as much as you can.\"` and polls internally in the background (with wake/scroll keepalive) up to a 2-minute max timeout so all 3 judges — including deep thinking & web search — finish reliably in one call.\n" +
		"  - Keep your `prompt` concise (<100 words). Only inspect a failed `pageId` with browser tools if a judge failed to submit or needs recovery.\n" +
		"- **Roles (the runtime enforces them)**: the goal is the user's satisfaction, fast; code that runs is good enough (a better model can refactor later).\n" +
		"  - `brother` is ChatGPT acting as the user (it knows their taste): agree the contract with it, ask it for the core logic and the tests, and show it screenshots: it decides whether this is what the user wants (YES / NOT YET). The runtime also asks it every few changes whether the work is on track; follow a CHANGE_DIRECTION.\n" +
		"  - `council` with screenshots goes to Claude + Gemini only: they judge whether it works (PASS / FAIL), not taste. Done = judges PASS and brother YES.\n" +
		"- **Brothers, Not Bosses**:\n" +
		"  - Treat the 3 outputs as candid feedback from sharp brothers — **you have zero obligation to obey them blindly**. Weigh their arguments against the real codebase, steal the sharpest insights or blind-spot catches, discard anything over-engineered or wrong, publish plain-English milestones via `direction_checkpoint` on bigger tasks, and own the final decision."
}

func findBridgeScript() string {
	var candidates []string
	if dir := config.UserDir(); dir != "" {
		candidates = append(candidates, filepath.Join(dir, "mentor-bridge.cjs"))
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "mentor-bridge.cjs"))
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, "work", "agent-stack", "vscode-cortex", "mentor-bridge.cjs"))
	}
	for _, script := range candidates {
		if fi, err := os.Stat(script); err == nil && !fi.IsDir() {
			return script
		}
	}
	return ""
}

func mentorEnabled(prefs modelPrefs) bool {
	if discoverMentorServer("") == nil {
		return false
	}
	if prefs.Mentor != nil {
		return *prefs.Mentor
	}
	return true
}

func discoverMentorServer(sessionKey string) *config.MCPServer {
	if findChromeExecutable() == "" {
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
		env = append(env, "CORTEX_SESSION_KEY="+sessionKey)
	}
	return &config.MCPServer{
		Command:    nodePath,
		Args:       []string{script, "--mode=mentor"},
		Env:        env,
		IsolateEnv: true,
	}
}

// browserEnabled reports whether Chrome Tab-Group MCP tools should be attached.
func browserEnabled(prefs modelPrefs) bool {
	if discoverBrowserServer() == nil {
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

// discoverBrowserServer connects to the user's EXISTING Chrome via the Cortex
// Browser Bridge extension and isolated Chrome Tab Groups:
//   - Never spawns a separate automated/test Chrome instance
//   - Never requires chrome://inspect/#remote-debugging
//   - IsolateEnv: true strips all Cortex API keys, OAuth tokens, and .env secrets
func discoverBrowserServer() *config.MCPServer {
	if findChromeExecutable() == "" {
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
		env = append(env, "CORTEX_SESSION_KEY="+cwd, "CORTEX_GROUP_NAME="+filepath.Base(cwd))
	}
	return &config.MCPServer{
		Command:    nodePath,
		Args:       []string{script, "--mode=browser"},
		Env:        env,
		IsolateEnv: true,
	}
}

func findChromeExecutable() string {
	if runtime.GOOS == "windows" {
		for _, p := range []string{
			filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
		} {
			if p != "" {
				if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
					return p
				}
			}
		}
	}
	if runtime.GOOS == "darwin" {
		const macChrome = "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
		if _, err := os.Stat(macChrome); err == nil {
			return macChrome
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
