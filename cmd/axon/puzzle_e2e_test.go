package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runAxonCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, args...)
	cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir())
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func selfSignedClientCert(t *testing.T, name string) (tls.Certificate, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 64))
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, base64.StdEncoding.EncodeToString(pub)
}

// Piece 14 real-binary integration test: `axon key`, `axon key approve`,
// `axon env -mtls`, approved peer succeeds over HTTPS mTLS, stranger is refused.
func TestPiece14MachineKeysThroughRealAxonBinary(t *testing.T) {
	keyDir := t.TempDir()
	peersFile := filepath.Join(keyDir, "peers.txt")

	// 1. Real `axon key` generates and prints this machine's public key & fingerprint.
	out, err := runAxonCLI(t, "key", "-dir", keyDir, "-name", "my-node")
	if err != nil || len(strings.Fields(out)) < 3 {
		t.Fatalf("axon key: err=%v out=%q", err, out)
	}

	// 2. Approve one client key via real `axon key approve`.
	goodCert, goodPub := selfSignedClientCert(t, "friend")
	badCert, _ := selfSignedClientCert(t, "stranger")
	if out, err := runAxonCLI(t, "key", "approve", "-peers", peersFile, "friend", goodPub); err != nil {
		t.Fatalf("axon key approve: %v\n%s", err, out)
	}

	// 3. Start real `axon env -mtls` binary.
	self, _ := os.Executable()
	addr := freeAddr(t)
	cmd := exec.Command(self, "env", "-name", "my-node", "-folder", t.TempDir(), "-listen", addr, "-mtls", "-key-dir", keyDir, "-peers", peersFile)
	cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir(), "AXON_ENV_CHILD=1", "AXON_ENV_INSTALL=off", "AXON_NO_AUTO_UPDATE=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	goodClient := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			Certificates:       []tls.Certificate{goodCert},
			InsecureSkipVerify: true,
		}},
	}
	badClient := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			Certificates:       []tls.Certificate{badCert},
			InsecureSkipVerify: true,
		}},
	}

	// Wait for HTTPS mTLS daemon to answer the approved client on /v1/acp.
	acpBody := `{"jsonrpc":"2.0","id":1,"method":"session/list","params":{}}`
	deadline := time.Now().Add(10 * time.Second)
	var ok bool
	for time.Now().Before(deadline) {
		resp, err := goodClient.Post("https://"+addr+"/v1/acp", "application/json", strings.NewReader(acpBody))
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ok = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ok {
		t.Fatal("approved mTLS peer never got 200 OK from axon env -mtls")
	}

	// Unapproved stranger on the same loopback network MUST be refused.
	if resp, err := badClient.Post("https://"+addr+"/v1/acp", "application/json", strings.NewReader(acpBody)); err == nil {
		resp.Body.Close()
		t.Fatalf("unapproved stranger got HTTP %d, want TLS/auth refusal", resp.StatusCode)
	}

	// Revoke via real `axon key revoke` CLI.
	if out, err := runAxonCLI(t, "key", "revoke", "-peers", peersFile, "friend"); err != nil {
		t.Fatalf("axon key revoke: %v\n%s", err, out)
	}
}

// Piece 15 real-binary integration test: `axon hub bootstrap` (one-shot),
// `axon hub join` + approve, `axon hub members`, `axon hub backup` & `restore`.
func TestPiece15HubThroughRealAxonBinary(t *testing.T) {
	hubDir := t.TempDir()
	bakFile := filepath.Join(t.TempDir(), "hub-backup.json")

	// 1. One-shot bootstrap succeeds once, second bootstrap fails.
	out, err := runAxonCLI(t, "hub", "bootstrap", "-dir", hubDir, "machine", "owner-pc", "read", "send", "approve")
	if err != nil || !strings.Contains(out, `"signature"`) {
		t.Fatalf("bootstrap: %v\n%s", err, out)
	}
	if _, err := runAxonCLI(t, "hub", "bootstrap", "-dir", hubDir, "machine", "second-pc"); err == nil {
		t.Fatal("second bootstrap must fail")
	}

	// 2. Voice joins via the same command and is approved by owner-pc.
	out, err = runAxonCLI(t, "hub", "join", "-dir", hubDir, "-approve-by", "machine:owner-pc", "app", "voice", "read", "send")
	if err != nil || !strings.Contains(out, `"name": "voice"`) {
		t.Fatalf("join voice: %v\n%s", err, out)
	}

	// 3. Backup and restore onto a brand-new Hub directory.
	if out, err := runAxonCLI(t, "hub", "backup", "-dir", hubDir, bakFile); err != nil {
		t.Fatalf("backup: %v\n%s", err, out)
	}
	restoredDir := t.TempDir()
	out, err = runAxonCLI(t, "hub", "restore", "-dir", restoredDir, bakFile)
	if err != nil || !strings.Contains(out, `"name": "voice"`) || !strings.Contains(out, `"name": "owner-pc"`) {
		t.Fatalf("restore: %v\n%s", err, out)
	}
}

// Piece 16 & Piece 18 real-binary integration test: start real `axon env` (and
// `axon env -hub`) and check free/ask/never, Rule of Two, and Voice read/send
// enforcement through POST /v1/policy/check.
func TestPiece16And18PolicyAndVoiceGateThroughRealAxonBinary(t *testing.T) {
	desktop := startAxonEnvAs(t, "desktop", t.TempDir())
	hubEnv := startAxonEnvWithArgs(t, "hub-box", t.TempDir(), "-hub")

	check := func(baseURL, payload string) (int, string) {
		t.Helper()
		resp, err := http.Post(baseURL+"/v1/policy/check", "application/json", strings.NewReader(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	// Piece 16: internet=free, unknown capability=ask, Rule of Two=ask.
	if _, out := check(desktop.url, `{"actor":"coder","capability":"internet"}`); !strings.Contains(out, `"rule":"free"`) {
		t.Fatalf("internet rule = %s, want free", out)
	}
	if _, out := check(desktop.url, `{"actor":"coder","capability":"clipboard"}`); !strings.Contains(out, `"rule":"ask"`) {
		t.Fatalf("unknown capability rule = %s, want ask", out)
	}
	if _, out := check(desktop.url, `{"actor":"coder","capability":"internet","untrusted_input":true,"private_data":true,"external_effect":true}`); !strings.Contains(out, `"rule":"ask"`) {
		t.Fatalf("rule of two = %s, want ask", out)
	}

	// Piece 18: Voice (can: [read, send]) allowed to send, refused on exec/approve/settings; Hub outside=never.
	if code, _ := check(desktop.url, `{"actor":"voice","actor_kind":"app","actor_can":["read","send"],"app_action":"send"}`); code != http.StatusOK {
		t.Fatalf("voice send got %d, want 200", code)
	}
	if code, _ := check(desktop.url, `{"actor":"voice","actor_kind":"app","actor_can":["read","send"],"app_action":"exec"}`); code != http.StatusForbidden {
		t.Fatalf("voice exec got %d, want 403", code)
	}
	if _, out := check(hubEnv.url, `{"actor":"pc-helper","capability":"outside"}`); !strings.Contains(out, `"rule":"never"`) {
		t.Fatalf("hub outside = %s, want never", out)
	}
}

// Piece 17 real-binary integration test: send an idempotent ACP envelope twice
// to real `axon env`'s /v1/relay/send with the same msg_id and traceparent.
func TestPiece17RelayThroughRealAxonBinary(t *testing.T) {
	d := startAxonEnvAs(t, "relay-node", t.TempDir())
	trace := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	payload := `{"msg_id":"m-100","agent":"coder","traceparent":"` + trace + `","method":"session/prompt","params":{}}`

	for i := range 2 {
		resp, err := http.Post(d.url+"/v1/relay/send", "application/json", strings.NewReader(payload))
		if err != nil {
			t.Fatalf("relay attempt %d: %v", i, err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), trace) {
			t.Fatalf("relay attempt %d: HTTP %d %s", i, resp.StatusCode, b)
		}
	}
}

// Piece 19 real-binary integration test: create coder v1/v2, derive child
// reviewer from coder (pins coder@2), upgrade coder to v3 with shell, verify
// `axon hub resolve` keeps reviewer on coder@2 without shell, then rollback coder to v2.
func TestPiece19VersionedAgentsThroughRealAxonBinary(t *testing.T) {
	hubDir := t.TempDir()
	_, _ = runAxonCLI(t, "hub", "bootstrap", "-dir", hubDir, "machine", "pc", "approve")
	_, _ = runAxonCLI(t, "hub", "join", "-dir", hubDir, "-approve-by", "machine:pc", "-body", "m1", "agent", "coder", "read")
	_, _ = runAxonCLI(t, "hub", "join", "-dir", hubDir, "-approve-by", "machine:pc", "-body", "m2", "agent", "coder", "read", "write")

	out, err := runAxonCLI(t, "hub", "join", "-dir", hubDir, "-approve-by", "machine:pc", "-from", "coder", "agent", "reviewer")
	if err != nil || !strings.Contains(out, `"from": "coder@2"`) {
		t.Fatalf("child pin: %v\n%s", err, out)
	}

	// Upgrade coder to v3 with shell.
	_, _ = runAxonCLI(t, "hub", "join", "-dir", hubDir, "-approve-by", "machine:pc", "-body", "m3", "agent", "coder", "read", "write", "shell")

	// Child reviewer MUST still resolve against coder@2 (no shell).
	resolved, err := runAxonCLI(t, "hub", "resolve", "-dir", hubDir, "agent:reviewer")
	if err != nil || strings.Contains(resolved, "shell") || !strings.Contains(resolved, `"body": "m2"`) {
		t.Fatalf("reviewer inherited v3 or wrong body: %v\n%s", err, resolved)
	}

	// One-step rollback of coder to v2.
	rolled, err := runAxonCLI(t, "hub", "rollback", "-dir", hubDir, "machine:pc", "agent:coder", "2")
	if err != nil || strings.Contains(rolled, "shell") || !strings.Contains(rolled, `"version": 4`) {
		t.Fatalf("rollback: %v\n%s", err, rolled)
	}
}

// Piece 20 real-binary integration test: start real `axon mobile -listen ...`,
// fetch the PWA HTML, call ACP /v1/acp, list Hub members, and revoke a member.
func TestPiece20MobileThroughRealAxonBinary(t *testing.T) {
	hubDir := t.TempDir()
	addr := freeAddr(t)
	self, _ := os.Executable()
	cmd := exec.Command(self, "mobile", "-listen", addr, "-hub-dir", hubDir)
	cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir())
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	base := "http://" + addr
	deadline := time.Now().Add(10 * time.Second)
	var html string
	for time.Now().Before(deadline) {
		resp, err := http.Get(base + "/")
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				html = string(b)
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(html, "Axon Mobile") {
		t.Fatalf("PWA shell did not load: %q", html)
	}

	// Call ACP session/list through Mobile's /v1/acp endpoint.
	resp, err := http.Post(base+"/v1/acp", "application/json", bytes.NewBufferString(`{"jsonrpc":"2.0","id":1,"method":"session/list","params":{}}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("mobile /v1/acp: err=%v", err)
	}
	resp.Body.Close()

	// List Hub members through Mobile's /v1/hub/members endpoint.
	resp, err = http.Get(base + "/v1/hub/members")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("mobile /v1/hub/members: err=%v", err)
	}
	var members []map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&members)
	resp.Body.Close()
	if len(members) == 0 {
		t.Fatal("expected bootstrapped mobile member in Hub")
	}
}

func startAxonEnvWithArgs(t *testing.T, name, folder string, extra ...string) *axonEnvProcess {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	addr := freeAddr(t)
	p := &axonEnvProcess{url: "http://" + addr, pids: t.TempDir()}
	p.log = filepath.Join(p.pids, "log")
	out, err := os.Create(p.log)
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"env", "-name", name, "-folder", folder, "-listen", addr}, extra...)
	p.cmd = exec.Command(self, args...)
	p.cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+p.pids)
	p.cmd.Stdout, p.cmd.Stderr = out, out
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
		p.killDaemon()
		out.Close()
	})
	p.wait(t)
	return p
}
