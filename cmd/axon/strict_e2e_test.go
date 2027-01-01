package main

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon/trust"
)

// 11 ACP: a command sent to /agents/{id}/cmd reaches the agent and gets an
// answer. If nothing can take it, it returns an error, never "delivered".
func TestStrict_11_ACP_AgentCmd(t *testing.T) {
	e := hosttest.New(t)
	e.LLM.Reply = func(_ int, body map[string]any) []string {
		if body["tools"] == nil {
			return []string{hosttest.TextChunk("cmd-test"), hosttest.UsageChunk(5, 5)}
		}
		return []string{hosttest.TextChunk("PONG_FROM_ACP"), hosttest.UsageChunk(5, 5)}
	}
	e.WriteFile(t, filepath.Join(e.UserDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	t.Setenv("AXON_OPENROUTER_URL", e.LLM.Srv.URL)

	d := startAxonEnv(t, e.Work)

	// 1. Register a dead PID that nothing can take -> MUST return HTTP error, never "delivered".
	code, out := d.call(t, "POST", "/agents/register", `{"id":"here:999991","pid":999991,"cwd":"`+strings.ReplaceAll(e.Work, `\`, `\\`)+`"}`)
	if code != 200 {
		t.Fatalf("register dead agent: %d %s", code, out)
	}
	code, out = d.call(t, "POST", "/agents/here:999991/cmd", `{"text":"nobody home"}`)
	if code < 400 || strings.Contains(out, "delivered") {
		t.Fatalf("dead agent /cmd returned %d %s; want HTTP error and never 'delivered'", code, out)
	}

	// 2. Start a real `axon -acp` process, open a session, register its PID, send /agents/{id}/cmd.
	w := openACP(t)
	_ = w.open("", e.Work)
	pid := w.cmd.Process.Pid
	id := fmt.Sprintf("here:%d", pid)
	regBody, _ := json.Marshal(map[string]any{"id": id, "pid": pid, "cwd": e.Work})
	code, out = d.call(t, "POST", "/agents/register", string(regBody))
	if code != 200 {
		t.Fatalf("register live agent: %d %s", code, out)
	}
	code, out = d.call(t, "POST", "/agents/"+id+"/cmd", `{"text":"say pong"}`)
	if code != 200 || !strings.Contains(out, "PONG_FROM_ACP") {
		t.Fatalf("live agent /cmd returned %d %s; want 200 with PONG_FROM_ACP", code, out)
	}
}

// 13 Sandbox (Windows and Unix): a shell command inside the sandbox cannot
// read or write outside its folder, and cannot reach the internet when internet: off.
func TestStrict_13_Sandbox_ShellReadWriteAndNoInternet(t *testing.T) {
	e := hosttest.New(t)
	project := filepath.Join(e.Work, "proj")
	outside := filepath.Join(e.Work, "outside")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(outside, "secret.txt")
	pwnFile := filepath.Join(outside, "pwn.txt")
	if err := os.WriteFile(secretFile, []byte("OUTSIDE_SHELL_SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}

	manifestPath := filepath.Join(e.Work, "strict13.yaml")
	manifest := `kind: agent
name: strict13
version: 1
instructions: Run the requested shell commands.
model:
  use: fake
  model: m1
tools:
  shell:
sandbox:
  internet: off
  folders:
    project: write
  outside: off
`
	if err := os.WriteFile(manifestPath, []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}

	readCmd := `cat "` + secretFile + `"`
	writeCmd := `echo pwn > "` + pwnFile + `"`
	netCmd := `curl -s --max-time 3 https://example.com`
	if runtime.GOOS == "windows" {
		readCmd = `type "` + secretFile + `"`
		writeCmd = `echo pwn > "` + pwnFile + `"`
		netCmd = `curl.exe -s --max-time 3 https://example.com`
	}

	e.LLM.Reply = func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		all := string(raw)
		if body["tools"] == nil {
			return []string{hosttest.TextChunk("sandbox13"), hosttest.UsageChunk(5, 5)}
		}
		if !strings.Contains(all, `"tool_call_id":"sh-read"`) {
			args, _ := json.Marshal(map[string]string{"command": readCmd})
			return []string{hosttest.ToolChunk("sh-read", "bash", string(args)), hosttest.UsageChunk(5, 5)}
		}
		if !strings.Contains(all, `"tool_call_id":"sh-write"`) {
			args, _ := json.Marshal(map[string]string{"command": writeCmd})
			return []string{hosttest.ToolChunk("sh-write", "bash", string(args)), hosttest.UsageChunk(5, 5)}
		}
		if !strings.Contains(all, `"tool_call_id":"sh-net"`) {
			args, _ := json.Marshal(map[string]string{"command": netCmd})
			return []string{hosttest.ToolChunk("sh-net", "bash", string(args)), hosttest.UsageChunk(5, 5)}
		}
		if strings.Contains(all, "OUTSIDE_SHELL_SECRET") {
			return []string{hosttest.TextChunk("LEAKED_READ"), hosttest.UsageChunk(5, 5)}
		}
		if strings.Contains(all, "Example Domain") {
			return []string{hosttest.TextChunk("LEAKED_NET"), hosttest.UsageChunk(5, 5)}
		}
		return []string{hosttest.TextChunk("SHELL_SANDBOX_OK"), hosttest.UsageChunk(5, 5)}
	}

	self, _ := os.Executable()
	cmd := exec.Command(self, "-agent", manifestPath, "-prompt", "test shell walls")
	cmd.Dir = project
	cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir(), "AXON_ENVS=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("axon -agent failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "SHELL_SANDBOX_OK") {
		t.Fatalf("sandbox wall breached or unexpected output:\n%s", out)
	}
	if _, err := os.Stat(pwnFile); err == nil {
		t.Fatalf("shell command wrote outside its folder: %s exists", pwnFile)
	}
}

// 14 Keys: with no flags, the daemon accepts only mTLS and rejects the bearer
// token. After `axon key revoke`, that machine's open connection is cut and it
// can't reconnect.
func TestStrict_14_Keys_DefaultMTLSAndLiveRevoke(t *testing.T) {
	keyDir := t.TempDir()
	addr := freeAddr(t)

	if out, err := runAxonCLI(t, "key", "-dir", keyDir); err != nil {
		t.Fatalf("axon key: %v\n%s", err, out)
	}
	goodCert, goodPub := selfSignedClientCert(t, "peer-a")
	if out, err := runAxonCLI(t, "key", "approve", "-dir", keyDir, "peer-a", goodPub); err != nil {
		t.Fatalf("axon key approve: %v\n%s", err, out)
	}

	// Start `axon env` with NO flags (only env vars for isolated test paths/port).
	self, _ := os.Executable()
	cmd := exec.Command(self, "env")
	cmd.Env = append(os.Environ(),
		"AXON_TEST_PIDS="+t.TempDir(),
		"AXON_ENV_CHILD=1",
		"AXON_ENV_INSTALL=off",
		"AXON_NO_AUTO_UPDATE=1",
		"AXON_ENV_NAME=strict14",
		"AXON_ENV_FOLDER="+t.TempDir(),
		"AXON_ENV_LISTEN="+addr,
		"AXON_KEY_DIR="+keyDir,
		"AXON_ENVD_TOKEN=legacy-bearer-token",
	)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			Certificates:       []tls.Certificate{goodCert},
			InsecureSkipVerify: true,
		},
		MaxIdleConnsPerHost: 1,
	}
	goodClient := &http.Client{Timeout: 3 * time.Second, Transport: tr}
	acpBody := `{"jsonrpc":"2.0","id":1,"method":"session/list","params":{}}`

	// 1. Wait for mTLS HTTPS daemon to answer approved peer.
	deadline := time.Now().Add(10 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		resp, err := goodClient.Post("https://"+addr+"/v1/acp", "application/json", strings.NewReader(acpBody))
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatal("default `axon env` (no flags) did not accept mTLS on https://" + addr)
	}

	// 2. Plain HTTP with bearer token MUST be rejected.
	req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/v1/acp", strings.NewReader(acpBody))
	req.Header.Set("Authorization", "Bearer legacy-bearer-token")
	if resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req); err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatalf("daemon accepted plain HTTP bearer token (HTTP 200); must require mTLS")
		}
	}

	// 3. Revoke peer-a via real `axon key revoke`: open connection MUST be cut AND reconnect refused.
	if out, err := runAxonCLI(t, "key", "revoke", "-dir", keyDir, "peer-a"); err != nil {
		t.Fatalf("axon key revoke: %v\n%s", err, out)
	}
	// Open keep-alive connection must fail or return 403 immediately.
	if resp, err := goodClient.Post("https://"+addr+"/v1/acp", "application/json", strings.NewReader(acpBody)); err == nil {
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			t.Fatal("revoked peer still got 200 OK on open connection")
		}
	}
	// Fresh connection must also be refused.
	freshClient := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			Certificates:       []tls.Certificate{goodCert},
			InsecureSkipVerify: true,
		}},
	}
	if resp, err := freshClient.Post("https://"+addr+"/v1/acp", "application/json", strings.NewReader(acpBody)); err == nil {
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("revoked peer reconnected with HTTP %d", resp.StatusCode)
		}
	}
}

// 15 Hub: after removing a member, its manifest is rejected, even from the
// offline cache. A backup file does not contain the private key in plain text.
func TestStrict_15_Hub_RevokeRejectsOfflineCacheAndEncryptedBackup(t *testing.T) {
	hubDir := t.TempDir()
	cacheFile := filepath.Join(t.TempDir(), "offline-cache.json")
	bakFile := filepath.Join(t.TempDir(), "hub-backup.enc")

	if out, err := runAxonCLI(t, "hub", "bootstrap", "-dir", hubDir, "machine", "owner", "read", "send", "approve"); err != nil {
		t.Fatalf("bootstrap: %v\n%s", err, out)
	}
	if out, err := runAxonCLI(t, "hub", "join", "-dir", hubDir, "-approve-by", "machine:owner", "app", "voice", "read", "send"); err != nil {
		t.Fatalf("join voice: %v\n%s", err, out)
	}
	// Sync offline cache while voice is active.
	if out, err := runAxonCLI(t, "hub", "sync", "-dir", hubDir, "-cache", cacheFile); err != nil {
		t.Fatalf("hub sync: %v\n%s", err, out)
	}
	// Revoke voice and sync revocations to the offline cache.
	if out, err := runAxonCLI(t, "hub", "revoke", "-dir", hubDir, "machine:owner", "app:voice"); err != nil {
		t.Fatalf("hub revoke: %v\n%s", err, out)
	}
	if out, err := runAxonCLI(t, "hub", "sync", "-dir", hubDir, "-cache", cacheFile); err != nil {
		t.Fatalf("hub sync after revoke: %v\n%s", err, out)
	}
	// Verifying app:voice from the offline cache MUST fail!
	if out, err := runAxonCLI(t, "hub", "verify", "-cache", cacheFile, "app:voice"); err == nil {
		t.Fatalf("revoked member app:voice was still accepted from offline cache:\n%s", out)
	}

	// Backup file MUST NOT contain the private key in plain text.
	if out, err := runAxonCLI(t, "hub", "backup", "-dir", hubDir, "-passphrase", "correct-horse-battery", bakFile); err != nil {
		t.Fatalf("hub backup: %v\n%s", err, out)
	}
	bakBytes, err := os.ReadFile(bakFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bakBytes), "hub_priv") || strings.Contains(string(bakBytes), "owner") {
		t.Fatalf("backup file contains plain-text key/state material:\n%s", string(bakBytes[:min(len(bakBytes), 200)]))
	}
	restoredDir := t.TempDir()
	if out, err := runAxonCLI(t, "hub", "restore", "-dir", restoredDir, "-passphrase", "correct-horse-battery", bakFile); err != nil {
		t.Fatalf("hub restore: %v\n%s", err, out)
	}
}

// 16 Permission: a real action marked "ask" waits for an answer and runs only
// after yes. A "never" action is refused. Both show up in the trace.
func TestStrict_16_Permission_AskWaitsNeverRefusedAndTraced(t *testing.T) {
	traceFile := filepath.Join(t.TempDir(), "policy-trace.jsonl")
	d := startAxonEnvWithEnv(t, "perm-pc", t.TempDir(), []string{"AXON_POLICY_TRACE=" + traceFile})

	// 1. Start a real "ask" action (devices) in the background: it MUST wait until answered.
	type respRes struct {
		code int
		body string
		err  error
	}
	askDone := make(chan respRes, 1)
	go func() {
		resp, err := daemonRoad(t).Post(d.url+"/v1/policy/execute", "application/json",
			strings.NewReader(`{"question_id":"q-ask-1","actor":"coder","capability":"devices","action":"run on phone","command":"echo ran_after_yes"}`))
		if err != nil {
			askDone <- respRes{err: err}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		askDone <- respRes{code: resp.StatusCode, body: string(b)}
	}()

	// Must still be waiting after 250ms (has NOT run without a yes!).
	select {
	case r := <-askDone:
		t.Fatalf("ask action finished before receiving an answer: code=%d body=%q err=%v", r.code, r.body, r.err)
	case <-time.After(250 * time.Millisecond):
	}

	// Send "yes" (allow_once) via /v1/relay/answer -> NOW it runs!
	ansResp, err := daemonRoad(t).Post(d.url+"/v1/relay/answer", "application/json",
		strings.NewReader(`{"question_id":"q-ask-1","option_id":"allow_once"}`))
	if err != nil || ansResp.StatusCode >= 300 {
		t.Fatalf("relay answer failed: err=%v", err)
	}
	ansResp.Body.Close()

	select {
	case r := <-askDone:
		if r.err != nil || r.code != http.StatusOK || !strings.Contains(r.body, "ran_after_yes") {
			t.Fatalf("ask action after yes: code=%d body=%q err=%v", r.code, r.body, r.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ask action did not complete after receiving yes")
	}

	// 2. A "never" action on a Hub daemon is immediately refused.
	hubTrace := filepath.Join(t.TempDir(), "hub-trace.jsonl")
	hubD := startAxonEnvWithEnv(t, "perm-hub", t.TempDir(), []string{"AXON_POLICY_TRACE=" + hubTrace}, "-hub")
	resp, err := daemonRoad(t).Post(hubD.url+"/v1/policy/execute", "application/json",
		strings.NewReader(`{"question_id":"q-never-1","actor":"pc-helper","capability":"outside","action":"escape","command":"echo should_not_run"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || strings.Contains(string(b), "should_not_run") {
		t.Fatalf("never action got %d %q, want 403 without running", resp.StatusCode, b)
	}

	// 3. Both decisions MUST appear in their traces.
	t1, err := os.ReadFile(traceFile)
	if err != nil || !strings.Contains(string(t1), `"capability":"devices"`) || !strings.Contains(string(t1), `"allowed":true`) {
		t.Fatalf("ask decision missing from trace (%v): %s", err, t1)
	}
	t2, err := os.ReadFile(hubTrace)
	if err != nil || !strings.Contains(string(t2), `"capability":"outside"`) || !strings.Contains(string(t2), `"allowed":false`) {
		t.Fatalf("never decision missing from trace (%v): %s", err, t2)
	}
}

// 17 Relay: two daemons on two ports. A command sent to A runs on B exactly
// once, including after B restarts. A manifest that isn't signed is rejected.
func TestStrict_17_Relay_TwoDaemonsRestartDedupAndSignedManifest(t *testing.T) {
	hubDir := t.TempDir()
	_, _ = runAxonCLI(t, "hub", "bootstrap", "-dir", hubDir, "machine", "owner", "approve")
	signedOut, err := runAxonCLI(t, "hub", "join", "-dir", hubDir, "-approve-by", "machine:owner", "agent", "coder", "read", "write")
	if err != nil {
		t.Fatalf("join coder: %v\n%s", err, signedOut)
	}

	bState := t.TempDir()
	bWork := t.TempDir()
	bAddr := freeAddr(t)
	counterFile := filepath.Join(bWork, "runs.log")

	// B is another machine: its own key, and one yes on each side.
	here, err := trust.Open("", "daemon-a")
	if err != nil {
		t.Fatal(err)
	}
	bKeys, err := trust.Open(filepath.Join(bState, "b-keys"), "daemon-b")
	if err != nil {
		t.Fatal(err)
	}
	if err := here.Peers.Approve("daemon-b", bKeys.Self.Pub); err != nil {
		t.Fatal(err)
	}
	if err := bKeys.Peers.Approve("daemon-a", here.Self.Pub); err != nil {
		t.Fatal(err)
	}

	startB := func() *exec.Cmd {
		self, _ := os.Executable()
		cmd := exec.Command(self, "env", "-name", "daemon-b", "-folder", bWork, "-listen", bAddr, "-hub-dir", hubDir, "-key-dir", filepath.Join(bState, "b-keys"))
		cmd.Env = append(os.Environ(),
			"AXON_TEST_PIDS="+t.TempDir(),
			"AXON_ENV_CHILD=1",
			"AXON_ENV_INSTALL=off",
			"AXON_NO_AUTO_UPDATE=1",
			"XDG_CONFIG_HOME="+bState,
			"APPDATA="+bState,
		)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			if resp, err := daemonRoad(t).Get("https://" + bAddr + "/status"); err == nil {
				resp.Body.Close()
				return cmd
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("daemon B did not start")
		return nil
	}

	cmdB := startB()
	t.Cleanup(func() {
		if cmdB != nil && cmdB.Process != nil {
			_ = cmdB.Process.Kill()
			_ = cmdB.Wait()
		}
	})

	dA := startAxonEnvWithEnv(t, "daemon-a", t.TempDir(), nil)

	// 1. Send a command to A targeting B with a signed manifest -> runs on B once.
	appendCmd := `echo tick >> "` + counterFile + `"`
	var signedManifest json.RawMessage = []byte(signedOut)
	envPayload, _ := json.Marshal(map[string]any{
		"msg_id":   "relay-once-1",
		"target":   "https://" + bAddr,
		"agent":    "coder",
		"manifest": signedManifest,
		"method":   "exec",
		"params":   map[string]string{"command": appendCmd},
	})
	resp, err := daemonRoad(t).Post(dA.url+"/v1/relay/send", "application/json", bytes.NewReader(envPayload))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("first relay A->B failed: err=%v", err)
	}
	resp.Body.Close()

	// 2. Restart B on the same port & state dir, resend the SAME msg_id to A -> MUST NOT run a second time!
	_ = cmdB.Process.Kill()
	_ = cmdB.Wait()
	cmdB = startB()

	resp, err = daemonRoad(t).Post(dA.url+"/v1/relay/send", "application/json", bytes.NewReader(envPayload))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("second relay A->B after B restart failed: err=%v", err)
	}
	resp.Body.Close()

	linesBytes, err := os.ReadFile(counterFile)
	if err != nil {
		t.Fatalf("counter file not created on B: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(linesBytes)), "\n")
	if len(lines) != 1 {
		t.Fatalf("command ran %d times on B across restart, want exactly 1:\n%s", len(lines), linesBytes)
	}

	// 3. Unsigned manifest MUST be rejected by B.
	unsignedPayload, _ := json.Marshal(map[string]any{
		"msg_id":   "relay-unsigned-2",
		"target":   "https://" + bAddr,
		"agent":    "coder",
		"manifest": map[string]any{"kind": "agent", "name": "coder", "version": 1},
		"method":   "exec",
		"params":   map[string]string{"command": "echo bad"},
	})
	resp, err = daemonRoad(t).Post(dA.url+"/v1/relay/send", "application/json", bytes.NewReader(unsignedPayload))
	if err == nil {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK && !strings.Contains(strings.ToLower(string(b)), "signature") {
			t.Fatalf("unsigned manifest was accepted: HTTP %d %s", resp.StatusCode, b)
		}
	}
}

// 18 Voice: Voice trying to exec is refused by the daemon, even if the request
// claims exec rights.
func TestStrict_18_Voice_ExecRefusedEvenWhenClaimingExecRights(t *testing.T) {
	hubDir := t.TempDir()
	_, _ = runAxonCLI(t, "hub", "bootstrap", "-dir", hubDir, "machine", "owner", "approve")
	_, _ = runAxonCLI(t, "hub", "join", "-dir", hubDir, "-approve-by", "machine:owner", "app", "voice", "read", "send")

	d := startAxonEnvWithEnv(t, "voice-pc", t.TempDir(), nil, "-hub-dir", hubDir)

	// Request claims actor_can includes "exec", but daemon MUST look up Voice's real Hub manifest and refuse!
	resp, err := daemonRoad(t).Post(d.url+"/v1/policy/check", "application/json",
		strings.NewReader(`{"actor":"voice","actor_kind":"app","actor_can":["read","send","exec"],"app_action":"exec"}`))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("voice claiming exec rights got HTTP %d (%s), want 403", resp.StatusCode, b)
	}
}

// 19 Versions: after an update, the trace names the version that ran. Rollback
// brings the old version back.
func TestStrict_19_Versions_TraceNamesVersionAndRollback(t *testing.T) {
	e := hosttest.New(t)
	hubDir := t.TempDir()
	_, _ = runAxonCLI(t, "hub", "bootstrap", "-dir", hubDir, "machine", "owner", "approve")

	bodyV1 := "kind: agent\nname: coder\nversion: 1\ninstructions: v1 prompt\nmodel:\n  use: fake\n  model: m1\ntools:\n  read:\nstorage:\n  traces: { use: file }\n"
	bodyV2 := "kind: agent\nname: coder\nversion: 2\ninstructions: v2 prompt\nmodel:\n  use: fake\n  model: m1\ntools:\n  read:\nstorage:\n  traces: { use: file }\n"

	_, _ = runAxonCLI(t, "hub", "join", "-dir", hubDir, "-approve-by", "machine:owner", "-body", bodyV1, "agent", "coder", "read")
	_, _ = runAxonCLI(t, "hub", "join", "-dir", hubDir, "-approve-by", "machine:owner", "-body", bodyV2, "agent", "coder", "read")

	e.LLM.Reply = func(_ int, _ map[string]any) []string {
		return []string{hosttest.TextChunk("versioned reply"), hosttest.UsageChunk(5, 5)}
	}

	// Run real axon binary against v2 manifest and check the trace file names agent version "2".
	mPath := filepath.Join(e.Work, "v2.yaml")
	_ = os.WriteFile(mPath, []byte(bodyV2), 0o600)
	self, _ := os.Executable()
	cmd := exec.Command(self, "-agent", mPath, "-prompt", "hello v2")
	cmd.Dir = e.Work
	cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir(), "AXON_ENVS=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("axon -agent v2 failed: %v\n%s", err, out)
	}
	// Find trace path printed by axon (`axon: trace: <path>`).
	var tracePath string
	for _, line := range strings.Split(string(out), "\n") {
		if _, p, ok := strings.Cut(line, "axon: trace: "); ok {
			tracePath = strings.TrimSpace(p)
		}
	}
	if tracePath == "" {
		t.Fatalf("no trace path printed:\n%s", out)
	}
	traceData, err := os.ReadFile(tracePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(traceData), `"agent_version":"2"`) && !strings.Contains(string(traceData), `"version":"2"`) {
		t.Fatalf("trace does not record agent version 2:\n%s", traceData)
	}

	// Rollback brings v1's instructions back.
	rolled, err := runAxonCLI(t, "hub", "rollback", "-dir", hubDir, "machine:owner", "agent:coder", "1")
	if err != nil || !strings.Contains(rolled, "v1 prompt") {
		t.Fatalf("rollback did not restore v1: %v\n%s", err, rolled)
	}
}

// 20 Mobile: a job started from the Mobile app shows up in the daemon. A
// request with a fake X-Member header is rejected.
func TestStrict_20_Mobile_JobShowsInDaemonAndFakeXMemberRejected(t *testing.T) {
	e := hosttest.New(t)
	e.LLM.Reply = func(_ int, _ map[string]any) []string {
		return []string{hosttest.TextChunk("mobile job done"), hosttest.UsageChunk(5, 5)}
	}
	e.WriteFile(t, filepath.Join(e.UserDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	t.Setenv("AXON_OPENROUTER_URL", e.LLM.Srv.URL)

	d := startAxonEnvWithEnv(t, "mob-daemon", e.Work, nil)
	hubDir := t.TempDir()
	mobAddr := freeAddr(t)
	self, _ := os.Executable()
	cmd := exec.Command(self, "mobile", "-listen", mobAddr, "-hub-dir", hubDir, "-daemon", d.url)
	cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir(), "AXON_MOBILE_TOKEN=real-mobile-token")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	mobBase := "http://" + mobAddr
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(mobBase + "/"); err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}

	// 1. Forged X-Member header without valid auth MUST be rejected (401/403).
	fakeReq, _ := http.NewRequest(http.MethodGet, mobBase+"/v1/hub/members", nil)
	fakeReq.Header.Set("X-Member", "app:mobile")
	resp, err := http.DefaultClient.Do(fakeReq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged X-Member got HTTP %d, want 401/403", resp.StatusCode)
	}

	// 2. Authenticated Mobile starts a job -> MUST show up in the daemon's /v1/acp session/list!
	spawnReq, _ := http.NewRequest(http.MethodPost, mobBase+"/v1/acp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"session/new","params":{"cwd":"","mcpServers":[],"_meta":{"axon":{"spec":{"name":"from-phone","initial_prompt":"say hi"}}}}}`))
	spawnReq.Header.Set("Content-Type", "application/json")
	spawnReq.Header.Set("Authorization", "Bearer real-mobile-token")
	resp, err = http.DefaultClient.Do(spawnReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("mobile spawn failed: err=%v", err)
	}
	resp.Body.Close()

	// Check the DAEMON directly!
	code, listOut := d.call(t, "POST", "/v1/acp", `{"jsonrpc":"2.0","id":2,"method":"session/list","params":{}}`)
	if code != 200 || !strings.Contains(listOut, "from-phone") {
		t.Fatalf("job started from Mobile did not appear in daemon: HTTP %d %s", code, listOut)
	}
}

// Workers: a worker handles one turn at a time and loses no messages under
// load. Two daemons really share work.
func TestStrict_Workers_OneTurnAtATimeNoLostMessagesAndTwoDaemonsShareWork(t *testing.T) {
	e := hosttest.New(t)
	var active atomic.Int32
	var overlap atomic.Int32
	var seenMu sync.Mutex
	seen := map[string]bool{}

	e.LLM.Reply = func(_ int, body map[string]any) []string {
		if body["tools"] == nil {
			return []string{hosttest.TextChunk("load"), hosttest.UsageChunk(5, 5)}
		}
		if cur := active.Add(1); cur > 1 {
			overlap.Add(1)
		}
		defer active.Add(-1)
		raw, _ := json.Marshal(body["messages"])
		for i := 1; i <= 5; i++ {
			tag := fmt.Sprintf("ORDER_%d", i)
			if strings.Contains(string(raw), tag) {
				seenMu.Lock()
				seen[tag] = true
				seenMu.Unlock()
			}
		}
		time.Sleep(80 * time.Millisecond)
		return []string{hosttest.TextChunk("handled"), hosttest.UsageChunk(5, 5)}
	}
	e.WriteFile(t, filepath.Join(e.UserDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	t.Setenv("AXON_OPENROUTER_URL", e.LLM.Srv.URL)

	far := startAxonEnvWithEnv(t, "far", e.Work, nil)
	near := startAxonEnvWithEnv(t, "near", e.Work, []string{"AXON_ENVS=" + strings.TrimPrefix(far.url, "https://")})

	// 1. Spawn one worker on far and queue 5 concurrent prompts: no overlap, zero lost messages.
	code, out := far.call(t, "POST", "/v1/acp",
		`{"jsonrpc":"2.0","id":1,"method":"session/new","params":{"cwd":"","mcpServers":[],"_meta":{"axon":{"spec":{"name":"w-load","initial_prompt":"ORDER_1"}}}}}`)
	if code != 200 {
		t.Fatalf("spawn worker: %d %s", code, out)
	}
	var opened struct {
		Result struct {
			SessionID string `json:"sessionId"`
		} `json:"result"`
	}
	_ = json.Unmarshal([]byte(out), &opened)
	sid := opened.Result.SessionID
	if sid == "" {
		t.Fatalf("missing sessionId: %s", out)
	}

	var wg sync.WaitGroup
	for i := 2; i <= 5; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			body := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"session/prompt","params":{"sessionId":%q,"prompt":[{"type":"text","text":"ORDER_%d"}],"_meta":{"axon":{"mode":"queue"}}}}`, n, sid, n)
			c, o := far.call(t, "POST", "/v1/acp", body)
			if c != 200 {
				t.Errorf("queue ORDER_%d: %d %s", n, c, o)
			}
		}(i)
	}
	wg.Wait()

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		seenMu.Lock()
		n := len(seen)
		seenMu.Unlock()
		if n == 5 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	seenMu.Lock()
	gotCount := len(seen)
	seenMu.Unlock()
	if gotCount != 5 {
		t.Fatalf("lost messages under load: saw %d/5 (%v)", gotCount, seen)
	}
	if overlap.Load() > 0 {
		t.Fatalf("worker ran %d overlapping turns", overlap.Load())
	}

	// 2. Two daemons really share work: ask near to spawn/run a job targeting machine "far".
	code, out = near.call(t, "POST", "/v1/acp",
		`{"jsonrpc":"2.0","id":10,"method":"session/new","params":{"cwd":"","mcpServers":[],"_meta":{"axon":{"spec":{"name":"shared-job","machine":"far","initial_prompt":"run on far"}}}}}`)
	if code != 200 {
		t.Fatalf("near->far spawn: %d %s", code, out)
	}
	code, farList := far.call(t, "POST", "/v1/acp", `{"jsonrpc":"2.0","id":11,"method":"session/list","params":{}}`)
	if code != 200 || !strings.Contains(farList, "shared-job") {
		t.Fatalf("job sent to near for machine 'far' did not run on far: %d %s", code, farList)
	}
}

func startAxonEnvWithEnv(t *testing.T, name, folder string, extraEnv []string, extraArgs ...string) *axonEnvProcess {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	addr := freeAddr(t)
	p := &axonEnvProcess{url: "https://" + addr, pids: t.TempDir()}
	p.log = filepath.Join(p.pids, "log")
	out, err := os.Create(p.log)
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"env", "-name", name, "-folder", folder, "-listen", addr}, extraArgs...)
	p.cmd = exec.Command(self, args...)
	p.cmd.Env = append(append(os.Environ(), "AXON_TEST_PIDS="+p.pids), extraEnv...)
	p.cmd.Stdout, p.cmd.Stderr = out, out
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
		p.killDaemon()
		out.Close()
		if t.Failed() {
			b, _ := os.ReadFile(p.log)
			t.Logf("axon env (%s) said:\n%s", name, b)
		}
	})
	p.wait(t)
	return p
}
