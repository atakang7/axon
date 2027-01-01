package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coding/browser"
	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/coding/ui"
	"github.com/atakang7/axon/v2/plug/files"
	axon "github.com/atakang7/axon/v2/runtime"
)

func TestEditorBridgeRollsBackAFailedModelSwitch(t *testing.T) {
	e := newCLIEnv(t)
	fakeOpenRouter(t)
	cfg, settings := bridgeSettings(t, e)
	b := startBridge(t, cfg, settings, sideModels{}, nil)
	b.ok(map[string]any{"type": "set_reasoning_effort", "reasoning_effort": "low"})

	old := newMainClient
	newMainClient = func(axon.Settings, string, string) (axon.Model, error) { return nil, errors.New("no client") }
	b.fails(map[string]any{"type": "select_route", "route": "alpha"}, "no client")
	b.fails(map[string]any{"type": "set_reasoning_effort", "reasoning_effort": "high"}, "no client")
	newMainClient = old

	prefs := loadModelPrefs()
	if prefs.ReasoningEffort != "low" || prefs.Routes["m1"] != "" {
		t.Errorf("failed switches leaked into prefs: %+v", prefs)
	}
	_ = b.close()
}

func TestACPHandleRemainingErrors(t *testing.T) {
	e := newCLIEnv(t)
	s := newTestACPServer(t, e, &bytes.Buffer{})
	defer s.close()
	ctx := context.Background()
	call := func(method, params string) (any, *acpRPCError) {
		return s.handle(ctx, acpRequest{Method: method, Params: json.RawMessage(params)})
	}
	for _, m := range []string{"session/load", "session/resume", "session/list", "session/set_config_option", "logout"} {
		if _, err := call(m, `{}`); err == nil || err.Code != -32601 {
			t.Errorf("%s = %v", m, err)
		}
	}
	if _, err := call("session/prompt", `{"sessionId":"ghost","prompt":[{"type":"text","text":"hi"}]}`); err == nil || err.Message != "unknown session" {
		t.Errorf("unknown session = %v", err)
	}
	res, rpcErr := call("session/new", `{}`)
	if rpcErr != nil {
		t.Fatal(rpcErr)
	}
	sid := res.(map[string]any)["sessionId"].(string)
	if _, err := call("session/prompt", `{"sessionId":"`+sid+`","prompt":[{"type":"image","data":"x"},{"type":"text","text":"  "}]}`); err == nil || !strings.Contains(err.Message, "no text") {
		t.Errorf("no text = %v", err)
	}
	// Other notifications and cancels of unknown sessions are ignored.
	s.handleNotification(acpRequest{Method: "session/other"})
	s.handleNotification(acpRequest{Method: "session/cancel", Params: json.RawMessage(`{"sessionId":"ghost"}`)})

	// Closing a session cancels the turn it is running.
	cancelled := false
	s.sessions[sid].stateMu.Lock()
	s.sessions[sid].cancel = func() { cancelled = true }
	s.sessions[sid].stateMu.Unlock()
	s.closeSession(sid)
	if !cancelled {
		t.Error("closing a session did not cancel its turn")
	}
}

func TestFindBridgeScriptFallbacks(t *testing.T) {
	e := newCLIEnv(t)
	tmp := filepath.Join(e.root, "tmp")
	_ = os.MkdirAll(tmp, 0o755)
	t.Setenv("TMP", tmp)
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TEMP", tmp)

	// No user dir: the embedded script is synced to the temp dir.
	clearUserDir(t)
	if got := browser.FindBridgeScript(); filepath.Dir(got) != tmp {
		t.Errorf("no user dir = %q", got)
	}

	old := browser.EmbeddedMentorBridge
	browser.EmbeddedMentorBridge = nil
	t.Cleanup(func() { browser.EmbeddedMentorBridge = old })
	exeDir := filepath.Join(e.root, "bin2")
	fakeExeAt(t, filepath.Join(exeDir, "axon"))
	if browser.FindBridgeScript() != "" {
		t.Error("nothing installed must find nothing")
	}
	e.writeFile(t, filepath.Join(exeDir, "mentor-bridge.cjs"), "//")
	if got := browser.FindBridgeScript(); got != filepath.Join(exeDir, "mentor-bridge.cjs") {
		t.Errorf("next to the binary = %q", got)
	}

	e2 := newCLIEnv(t)
	browser.EmbeddedMentorBridge = nil
	e2.writeFile(t, filepath.Join(e2.userDir, "mentor-bridge.cjs"), "//")
	if got := browser.FindBridgeScript(); got != filepath.Join(e2.userDir, "mentor-bridge.cjs") {
		t.Errorf("user dir = %q", got)
	}

	// With Chrome and node but no script, nothing is discovered.
	e2.installFakeBrowser(t)
	_ = os.Remove(filepath.Join(e2.userDir, "mentor-bridge.cjs"))
	_ = os.Remove(filepath.Join(exeDir, "mentor-bridge.cjs"))
	if browser.DiscoverServer() != nil || browser.DiscoverMentorServer("k") != nil {
		t.Error("no script means no bridge")
	}
}

func clearUserDir(t *testing.T) {
	t.Helper()
	for _, v := range []string{"XDG_CONFIG_HOME", "HOME", "USERPROFILE", "APPDATA", "AXON_HOME"} {
		t.Setenv(v, "")
	}
	if d := config.UserDir(); d != "" {
		t.Skipf("user dir still resolves to %s", d)
	}
}

func fakeExeAt(t *testing.T, path string) {
	t.Helper()
	old := executable
	oldB := browser.Executable
	executable = func() (string, error) { return path, nil }
	browser.Executable = func() (string, error) { return path, nil }
	t.Cleanup(func() { executable = old; browser.Executable = oldB })
}

func TestMentorAndBrowserDiscoveryEdges(t *testing.T) {
	e := newCLIEnv(t)
	e.installFakeBrowser(t)
	for v, want := range map[string]bool{"on": true, "0": false} {
		t.Setenv("AXON_MENTOR", v)
		if got := mentorEnabled(modelPrefs{}); got != want {
			t.Errorf("AXON_MENTOR=%s: %v", v, got)
		}
	}
	// Chrome without node.
	pf := filepath.Join(e.root, "pf")
	e.writeFile(t, filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"), "")
	t.Setenv("ProgramFiles", pf)
	t.Setenv("PATH", filepath.Join(e.root, "empty"))
	if browser.DiscoverServer() != nil || browser.DiscoverMentorServer("") != nil {
		t.Error("no node means no bridge")
	}
	t.Setenv("ProgramFiles", "")
	t.Setenv("ProgramFiles(x86)", "")
	t.Setenv("LOCALAPPDATA", "")
	if browser.FindChromeFor("windows") != "" {
		t.Error("no install dirs means no Chrome")
	}
	mac := filepath.Join(e.root, "Chrome")
	_ = os.WriteFile(mac, nil, 0o755)
	old := browser.MacChromePath
	browser.MacChromePath = mac
	defer func() { browser.MacChromePath = old }()
	if browser.FindChromeFor("darwin") != mac {
		t.Error("mac Chrome not found")
	}
	many := []catalogModel{{ID: "a", Name: "a", Tools: true}, {ID: "b", Name: "b", Tools: true}}
	if got := searchCatalog(many, "", nil, 1); len(got) != 1 {
		t.Errorf("limit = %d", len(got))
	}
	if len(browser.NewAgentTag()) != 6 {
		t.Error("agent tag")
	}
}

func TestCatalogLeftovers(t *testing.T) {
	e := newCLIEnv(t)
	fakeOpenRouter(t)
	ctx := context.Background()

	// A fresh cache is served without a fetch; a stale one when the fetch fails.
	cache := filepath.Join(e.userDir, "catalog-v3.json")
	write := func(at time.Time) {
		b, _ := json.Marshal(map[string]any{"fetched": at, "models": []catalogModel{{ID: "cached/m"}}})
		e.writeFile(t, cache, string(b))
	}
	write(time.Now())
	if ms, err := loadCatalog(ctx); err != nil || len(ms) != 1 || ms[0].ID != "cached/m" {
		t.Errorf("fresh cache = %v, %v", ms, err)
	}
	write(time.Now().Add(-1000 * time.Hour))
	old := openRouterAPI
	openRouterAPI = "http://127.0.0.1:1"
	if ms, err := loadCatalog(ctx); err != nil || len(ms) != 1 {
		t.Errorf("stale cache on failure = %v, %v", ms, err)
	}
	openRouterAPI = old

	if modelSupportsVision(axon.Settings{}, "fake", "") {
		t.Error("no model has no vision")
	}
	if err := getJSON(ctx, "://bad", time.Second, nil); err == nil {
		t.Error("bad url must fail")
	}

	// Model prefs cannot be saved under a file.
	blocker := filepath.Join(e.root, "blocker")
	_ = os.WriteFile(blocker, nil, 0o644)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(blocker, "cfg"))
	t.Setenv("AXON_HOME", filepath.Join(blocker, "cfg"))
	if err := saveModelPrefs(modelPrefs{}); err == nil {
		t.Error("save under a file must fail")
	}
}

func TestSmallLeftovers(t *testing.T) {
	e := newCLIEnv(t)

	// costmap: no default trace, unreadable trace.
	if err := costmapCmd([]string{filepath.Join(e.root, "missing.jsonl")}); err == nil {
		t.Error("missing trace must fail")
	}
	cache, _ := os.UserCacheDir()
	_ = os.MkdirAll(cache, 0o755)
	if err := costmapCmd(nil); err == nil || !strings.Contains(err.Error(), "no trace") {
		t.Errorf("no trace = %v", err)
	}
	if statsDefaultPath() != "" {
		t.Error("no trace dir means no trace")
	}

	_ = os.Remove(filepath.Join(e.userDir, "models.json"))
	// mode: no models.json, and a prompt without the agile headings.
	if prefsMode() != "" {
		t.Error("no prefs file means no mode")
	}
	if promptSection("abc", "# A", "# B") != "" || promptSection("# B x # A", "# A", "# B") != "" {
		t.Error("missing or reversed headings give no section")
	}

	// history: a tool result cut inside a multi-byte rune keeps whole runes.
	long := strings.Repeat("a", historyResultLimit-1) + "é" + "tail"
	h := historyOf(&axon.Session{Messages: []axon.Msg{{Role: "tool", Content: long}}})
	got := h["messages"].([]axon.Msg)[0].Content
	if !strings.HasSuffix(got, "\n[...]") || strings.Contains(got, "�") || len(got) != historyResultLimit-1+len("\n[...]") {
		t.Errorf("cut = %d bytes", len(got))
	}

	// side models: an explorer on an unknown provider.
	if _, err := resolveSideModels(config.Config{Provider: "fake", Explorer: config.ExplorerRef{Provider: "ghost", Model: "x"}}, axon.Settings{}, nil); err == nil || !strings.Contains(err.Error(), "explorer x") {
		t.Errorf("explorer error = %v", err)
	}

	// update state with no path.
	if !loadUpdateState("").LastCheck.IsZero() {
		t.Error("no path loads nothing")
	}
	saveUpdateState("", updateState{LastCheck: time.Now()})

	// A backup slot that cannot be cleared (a running old copy) gets a unique name; the swap still lands.
	dir := t.TempDir()
	exe := filepath.Join(dir, "axon")
	_ = os.WriteFile(exe, []byte("old"), 0o755)
	_ = os.MkdirAll(filepath.Join(exe+".old", "x"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "cand"), []byte("new"), 0o755)
	if err := atomicSwapBinary(exe, filepath.Join(dir, "cand")); err != nil {
		t.Errorf("blocked backup: %v", err)
	}
	if b, _ := os.ReadFile(exe); string(b) != "new" {
		t.Errorf("exe = %q", b)
	}

	// The real browser opener starts a process.
	self, _ := os.Executable()
	c := exec.Command(self, "-test.run=^$")
	if err := startCommand(c); err != nil {
		t.Fatal(err)
	}
	_ = c.Wait()
}

func TestMemoryImportAndMigrateErrors(t *testing.T) {
	e := newCLIEnv(t)
	mem := func(args ...string) error {
		var err error
		captureStdout(t, func() { err = memoryCmd(args) })
		return err
	}
	dir := filepath.Join(e.root, "mem")
	e.writeFile(t, filepath.Join(dir, "plain.md"), "no frontmatter\n")
	e.writeFile(t, filepath.Join(dir, "open.md"), "---\ntype: user\nno end\n")
	e.writeFile(t, filepath.Join(dir, "long.md"), "---\ntype: user\n---\n"+strings.Repeat("word ", 100))
	if err := mem("import", dir); err != nil {
		t.Fatal(err)
	}
	r, ok := mdMemory(filepath.Join(dir, "long.md"))
	if !ok || len(strings.Fields(r.Text)) != 80 {
		t.Errorf("long body = %d words", len(strings.Fields(r.Text)))
	}
	e.writeFile(t, filepath.Join(dir, "bad.md"), "---\ntype: feedback\n---\n<AXON_MEMORY>quoted</AXON_MEMORY>\n")
	if err := mem("import", dir); err == nil {
		t.Error("a record the store rejects must fail the import")
	}

	failWorld(t)
	if err := mem("migrate"); err == nil {
		t.Error("world failure must stop migrate")
	}
}

func TestMigrateMemoryWriteError(t *testing.T) {
	e := newCLIEnv(t)
	settings := axon.DefaultSettings()
	settings.Session.DataDir = filepath.Join(e.root, "data")
	blocker := filepath.Join(e.root, "file")
	e.writeFile(t, blocker, "")
	settings.Memory.Path = filepath.Join(blocker, "m.jsonl")
	m, err := axon.OpenMemory(files.Memory(filepath.Join(e.root, "m.jsonl")), nil)
	if err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() { err = migrateMemory(m, settings, false) })
	if err == nil {
		t.Error("migrate went on without a backup")
	}
}

func TestInteractiveAgentStartFailure(t *testing.T) {
	e := newCLIEnv(t)
	e.writeAgent(t, "provider: fake\nmodel: m1\nmcp_servers:\n  x: {command: '"+filepath.Join(e.root, "nope")+"'}\n")
	old := runUI
	runUI = func(context.Context, *ui.Bridge, ui.Options) error { t.Error("UI started"); return nil }
	defer func() { runUI = old }()
	if _, _, err := runArgs(t); err == nil {
		t.Error("agent start failure must surface")
	}
}
