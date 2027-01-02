package e2e

import (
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

	"github.com/atakang7/axon/acp/key"
	"github.com/atakang7/axon/agents/coder/host/hosttest"
	"github.com/atakang7/axon/apps/mobile"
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

	// 1. Real `axon key` generates and prints this machine's public key & fingerprint.
	out, err := runAxonCLI(t, "key", "-dir", keyDir)
	if err != nil || len(strings.Fields(out)) < 3 {
		t.Fatalf("axon key: err=%v out=%q", err, out)
	}

	// 2. Approve one client key via real `axon key approve`.
	goodCert, goodPub := selfSignedClientCert(t, "friend")
	badCert, _ := selfSignedClientCert(t, "stranger")
	if out, err := runAxonCLI(t, "key", "approve", "-dir", keyDir, "friend", goodPub); err != nil {
		t.Fatalf("axon key approve: %v\n%s", err, out)
	}

	// 3. Start real `axon env -mtls` binary.
	self, _ := os.Executable()
	addr := freeAddr(t)
	cmd := exec.Command(self, "daemon", "env", "-name", "my-node", "-folder", t.TempDir(), "-listen", addr, "-key-dir", keyDir)
	cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir(), "AXON_ENV_INSTALL=off", "AXON_NO_AUTO_UPDATE=1")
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
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("unapproved stranger got HTTP %d, want 403", resp.StatusCode)
		}
	}

	// Revoke via real `axon key revoke` CLI.
	if out, err := runAxonCLI(t, "key", "revoke", "-dir", keyDir, "friend"); err != nil {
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

// Piece 17 real-binary integration test: send an idempotent ACP envelope twice
// to real `axon env`'s /v1/relay/send with the same msg_id and traceparent.
func TestPiece17RelayThroughRealAxonBinary(t *testing.T) {
	d := startAxonEnvAs(t, "relay-node", t.TempDir())
	trace := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	payload := `{"msg_id":"m-100","agent":"coder","traceparent":"` + trace + `","method":"session/prompt","params":{}}`

	for i := range 2 {
		resp, err := daemonRoad(t).Post(d.url+"/v1/relay/send", "application/json", strings.NewReader(payload))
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

// Piece 20 through the real program: the phone logs in with its key, sees the
// machine's question, answers it and changes its rules; without the key nothing.
func TestPiece20MobileThroughRealAxonBinary(t *testing.T) {
	path := os.Getenv("PATH")
	hosttest.New(t)
	t.Setenv("PATH", path)
	t.Setenv("AXON_ENVS", "off")
	d := startAxonEnvAs(t, "pc", t.TempDir())

	addr := freeAddr(t)
	self, _ := os.Executable()
	cmd := exec.Command(self, "mobile", "-listen", addr)
	cmd.Env = append(os.Environ(), "AXON_TEST_PIDS="+t.TempDir(), "AXON_MOBILE_TOKEN=", "AXON_ENV_LISTEN="+strings.TrimPrefix(d.url, "https://"))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })

	login := ""
	phone := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, "http://"+addr+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+login)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err.Error()
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	var html string
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && html == ""; time.Sleep(20 * time.Millisecond) {
		if code, out := phone("GET", "/", ""); code == 200 {
			html = out
		}
	}
	if !strings.Contains(html, "Axon Mobile") {
		t.Fatalf("the page did not load: %q", html)
	}
	for _, p := range []string{"/v1/relay/questions", "/v1/rules", "/v1/hub/members"} {
		if code, _ := phone("GET", p, ""); code != 403 {
			t.Fatalf("%s answered %d without the key", p, code)
		}
	}
	b, err := os.ReadFile(mobile.KeyFile())
	if err != nil {
		t.Fatal(err)
	}
	login = strings.TrimSpace(string(b))

	if code, out := phone("POST", "/v1/acp", `{"jsonrpc":"2.0","id":1,"method":"session/list","params":{}}`); code != 200 {
		t.Fatalf("listing agents: %d %s", code, out)
	}
	if code, out := phone("GET", "/v1/hub/members", ""); code != 200 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("listing members: %d %s", code, out)
	}

	done := make(chan string, 1)
	go func() {
		_, out := d.callAs(t, key.Agent, "coder", "job", "/exec", `{"command":"echo from-the-phone"}`)
		done <- out
	}()
	var open []struct {
		ID string `json:"question_id"`
	}
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && len(open) == 0; time.Sleep(20 * time.Millisecond) {
		_, out := phone("GET", "/v1/relay/questions", "")
		_ = json.Unmarshal([]byte(out), &open)
	}
	if len(open) == 0 {
		t.Fatal("the question did not reach the phone")
	}
	if code, out := phone("POST", "/v1/relay/answer", `{"question_id":"`+open[0].ID+`","option_id":"allow_once"}`); code != 204 {
		t.Fatalf("answering from the phone: %d %s", code, out)
	}
	if out := <-done; !strings.Contains(out, "from-the-phone") {
		t.Fatalf("the command did not run after the yes: %s", out)
	}

	if code, out := phone("POST", "/v1/rules", `{"door":"outside","rule":"never"}`); code != 200 {
		t.Fatalf("changing a rule: %d %s", code, out)
	}
	if code, _ := d.callAs(t, key.Agent, "coder", "job-2", "/exec", `{"command":"echo no"}`); code != 403 {
		t.Fatalf("the phone said never, the machine answered %d", code)
	}
}

func startAxonEnvWithArgs(t *testing.T, name, folder string, extra ...string) *axonEnvProcess {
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
	args := append([]string{"daemon", "env", "-name", name, "-folder", folder, "-listen", addr}, extra...)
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
		waitGone(p.pids) // its agents are programs of their own
		out.Close()
	})
	p.wait(t)
	return p
}
