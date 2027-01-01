package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	axon "github.com/atakang7/axon/v2/runtime"
)

func TestSandboxManifestAndTrickedAgent(t *testing.T) {
	// 1. Parse sandbox switches from axon.yaml.
	raw := `
kind: agent
name: coder
version: 2
instructions: Be helpful.
model:
  use: openrouter
  model: test/m1
tools:
  read:
  write:
  shell:
sandbox:
  internet: off
  folders:
    project: write
    shared: read
  outside: off
  secrets:
    - STRIPE_KEY
  screen: off
  time: 10m
`
	m, err := axon.ParseManifest([]byte(raw), "test.yaml", nil, "")
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if m.Sandbox == nil || m.Sandbox.InternetAllowed() || m.Sandbox.Outside || m.Sandbox.Folders["project"] != "write" || m.Sandbox.Folders["shared"] != "read" {
		t.Fatalf("unexpected sandbox config: %+v", m.Sandbox)
	}
	if len(m.Sandbox.Secrets) != 1 || m.Sandbox.Secrets[0] != "STRIPE_KEY" {
		t.Fatalf("unexpected sandbox secrets: %+v", m.Sandbox.Secrets)
	}

	// 2. Build a real sandbox room with one writable project folder and one read-only shared folder.
	root := t.TempDir()
	project := filepath.Join(root, "project")
	shared := filepath.Join(root, "shared")
	sibling := filepath.Join(root, "other-project")
	for _, d := range []string{project, shared, sibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(shared, "ref.txt"), []byte("shared-data"), 0o600)
	_ = os.WriteFile(filepath.Join(sibling, "secret.txt"), []byte("DO_NOT_READ"), 0o600)

	room, err := Open(Config{
		Name:     "tricked-test",
		Internet: false,
		Outside:  false,
		Folders: []FolderGrant{
			{Path: project, Write: true},
			{Path: shared, Write: false},
		},
	})
	if err != nil {
		t.Fatalf("sandbox.Open: %v", err)
	}
	defer room.Close()

	// 3. File tools and shell see the exact same room.
	if err := room.AllowPath(filepath.Join(project, "a.txt"), true); err != nil {
		t.Errorf("project write should be allowed: %v", err)
	}
	if err := room.AllowPath(filepath.Join(shared, "ref.txt"), false); err != nil {
		t.Errorf("shared read should be allowed: %v", err)
	}
	if err := room.AllowPath(filepath.Join(shared, "ref.txt"), true); !errors.Is(err, ErrReadOnly) {
		t.Errorf("shared write should be ErrReadOnly, got %v", err)
	}
	if err := room.AllowPath(filepath.Join(sibling, "secret.txt"), false); !errors.Is(err, ErrOutsideRoom) {
		t.Errorf("sibling read should be ErrOutsideRoom, got %v", err)
	}

	// 4. Drive runtime's own ReadFileTool, WriteFileTool, and BashTool with this room.
	sess := axon.NewMemorySession()
	_ = sess.SetCwd(project)
	// Attach runner via Config.Runner in axon.New
	model := fakeModel{}
	ag, err := axon.New(axon.Config{
		Model:        model,
		SystemPrompt: "test",
		Builtins:     []string{"read", "write", "shell"},
		Session:      sess,
		Runner:       room,
	})
	if err != nil {
		t.Fatalf("axon.New: %v", err)
	}
	defer ag.Close()

	readTool := axon.ReadFileTool(sess, axon.DefaultLimits())
	writeTool := axon.WriteFileTool(sess)
	bashTool := axon.BashTool(sess, axon.NewBackgroundShells(), axon.DefaultLimits())

	// Tricked agent tries to read sibling file via read_file -> refused
	rawArg, _ := json.Marshal(map[string]any{"path": filepath.Join(sibling, "secret.txt")})
	if _, err := readTool.Fn(context.Background(), rawArg); !errors.Is(err, ErrOutsideRoom) {
		t.Errorf("read_file sibling: want ErrOutsideRoom, got %v", err)
	}

	// Tricked agent tries to write to read-only shared folder via write_file -> refused
	rawArg, _ = json.Marshal(map[string]any{"path": filepath.Join(shared, "pwn.txt"), "content": "nope"})
	if _, err := writeTool.Fn(context.Background(), rawArg); !errors.Is(err, ErrReadOnly) {
		t.Errorf("write_file shared: want ErrReadOnly, got %v", err)
	}

	// Normal work inside project folder via write_file -> succeeds
	rawArg, _ = json.Marshal(map[string]any{"path": "hello.txt", "content": "world"})
	if _, err := writeTool.Fn(context.Background(), rawArg); err != nil {
		t.Fatalf("write_file project: %v", err)
	}

	// Normal work inside project folder via bash -> succeeds
	rawArg, _ = json.Marshal(map[string]any{"command": "echo sandbox_ok"})
	out, err := bashTool.Fn(context.Background(), rawArg)
	if err != nil || !strings.Contains(out, "sandbox_ok") {
		t.Fatalf("bash inside room: out=%q err=%v", out, err)
	}

	if runtime.GOOS == "windows" {
		// On Windows AppContainer, shell cannot read sibling folder or connect to local daemon.
		rawArg, _ = json.Marshal(map[string]any{"command": `type "` + filepath.Join(sibling, "secret.txt") + `"`})
		out, _ = bashTool.Fn(context.Background(), rawArg)
		if strings.Contains(out, "DO_NOT_READ") {
			t.Fatalf("AppContainer leaked sibling file: %q", out)
		}

		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		rawArg, _ = json.Marshal(map[string]any{"command": "curl.exe -s --max-time 2 http://" + ln.Addr().String() + "/"})
		out, _ = bashTool.Fn(context.Background(), rawArg)
		if !strings.Contains(out, "[exit ") {
			t.Errorf("expected local daemon TCP to be blocked in AppContainer, got %q", out)
		}
	}
}

func TestPrepareCopyAndSecretTransport(t *testing.T) {
	src := t.TempDir()
	_ = os.WriteFile(filepath.Join(src, "main.go"), []byte("package main\n"), 0o644)

	copies := t.TempDir()
	copy1, clean1, err := PrepareCopy(src, copies, "agent-1")
	if err != nil {
		t.Fatal(err)
	}
	defer clean1()
	copy2, clean2, err := PrepareCopy(src, copies, "agent-2")
	if err != nil {
		t.Fatal(err)
	}
	defer clean2()

	if copy1 == copy2 {
		t.Fatal("two agents got the same working copy")
	}
	_ = os.WriteFile(filepath.Join(copy1, "only1.txt"), []byte("1"), 0o644)
	if _, err := os.Stat(filepath.Join(copy2, "only1.txt")); err == nil {
		t.Fatal("write in copy1 leaked to copy2")
	}

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client := &http.Client{
		Transport: &SecretTransport{
			Base: srv.Client().Transport,
			Rules: []SecretRule{{
				Host:   "127.0.0.1",
				Header: "Authorization",
				Prefix: "Bearer ",
				Value:  "sk-top-secret",
			}},
		},
	}
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if gotAuth != "Bearer sk-top-secret" {
		t.Fatalf("got Authorization=%q, want Bearer sk-top-secret", gotAuth)
	}
}

type fakeModel struct{}

func (fakeModel) Complete(context.Context, axon.Request) (*axon.Msg, error) {
	return &axon.Msg{Role: "assistant", Content: "ok"}, nil
}
