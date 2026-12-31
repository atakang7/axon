package axon

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestRuntimeImportBoundaries ensures the core runtime library (runtime/, package axon)
// never pulls in higher-level product packages (voice, coding, env daemon,
// or tailscale). Keep dependencies one-way.
func TestRuntimeImportBoundaries(t *testing.T) {
	forbidden := []string{
		"github.com/atakang7/axon/v2/env",
		"github.com/atakang7/axon/v2/voice",
		"github.com/atakang7/axon/v2/coding",
		"github.com/atakang7/axon/v2/plug",
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbidden {
				if path == bad || strings.HasPrefix(path, bad+"/") {
					t.Errorf("%s imports forbidden package %q; keep runtime decoupled from higher-level components", name, path)
				}
			}
		}
	}
}

// TestRuntimeNoOpenRouter ensures the runtime contains no OpenRouter name,
// address, field, or product-specific switch. OpenRouter lives in plug/openrouter.
func TestRuntimeNoOpenRouter(t *testing.T) {
	forbidden := []string{
		"openrouter",
		"WebSearch",
		"web_search",
		"ProviderSort",
		"provider_sort",
		"ProviderZDR",
		"provider_zdr",
		"MiddleOut",
		"middle_out",
		"Verbosity",
		"NewFreeFirstClient",
		"freeFirstClient",
		"costRouter",
		"RoutingConfig",
		"DefaultReferer",
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(".", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(data)
		lower := strings.ToLower(src)
		for _, tok := range forbidden {
			if tok == "openrouter" {
				if strings.Contains(lower, tok) {
					t.Errorf("%s mentions %q; runtime must stay provider-agnostic", name, tok)
				}
				continue
			}
			if strings.Contains(src, tok) {
				t.Errorf("%s contains OpenRouter-specific identifier %q; move it to plug/openrouter", name, tok)
			}
		}
	}
}

// TestRuntimeNoNetwork ensures the runtime carries no knowledge of remote
// machines, daemons, or env_* device tools. Those are passed in as custom tools.
func TestRuntimeNoNetwork(t *testing.T) {
	forbidden := []string{
		"env/client",
		"EnvTools",
		"TrustPeer",
		"env_exec",
		"env_list",
		"env_put",
		"env_fetch",
		"env_output",
		"envFails",
		"envFailCap",
	}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(".", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		src := string(data)
		for _, tok := range forbidden {
			if strings.Contains(src, tok) {
				t.Errorf("%s contains network/device reference %q; keep runtime decoupled from machines", name, tok)
			}
		}
	}
}

// TestStandaloneRuntimeCompilesWithoutNetworkAndHasNoDeviceTools proves that a
// tiny standalone program importing only runtime compiles with zero machine,
// daemon, or plug packages, runs an agent turn, and exposes zero env_* tools
// or prompts.
func TestStandaloneRuntimeCompilesWithoutNetworkAndHasNoDeviceTools(t *testing.T) {
	dir := t.TempDir()
	mainSrc := `package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	axon "github.com/atakang7/axon/v2/runtime"
)

type stubModel struct {
	tools  []string
	system string
}

func (m *stubModel) Complete(_ context.Context, req axon.Request) (*axon.Msg, error) {
	for _, msg := range req.Messages {
		if msg.Role == "system" {
			m.system += msg.Content + "\n"
		}
	}
	for _, tool := range req.Tools {
		m.tools = append(m.tools, tool.Name)
	}
	if req.Stream.Token != nil {
		req.Stream.Token("ok")
	}
	return &axon.Msg{Role: "assistant", Content: "ok"}, nil
}

func main() {
	m := &stubModel{}
	work := os.Args[1]
	ag, err := axon.New(axon.Config{
		Model:        m,
		SystemPrompt: "You are a minimal agent.",
		Cwd:          work,
		Session:      axon.LoadOrCreateSessionAt(filepath.Join(work, "session.json")),
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer ag.Close()
	res, err := ag.Step(context.Background(), "hello")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	out, _ := json.Marshal(struct {
		Reply  string   ` + "`json:\"reply\"`" + `
		Tools  []string ` + "`json:\"tools\"`" + `
		System string   ` + "`json:\"system\"`" + `
	}{Reply: res.Assistant, Tools: m.tools, System: m.system})
	fmt.Println(string(out))
}
`
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	repoRoot, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}

	// 1. Check transitive dependencies compiled into the tiny program.
	listCmd := exec.Command("go", "list", "-deps", mainPath)
	listCmd.Dir = repoRoot
	depsOut, err := listCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps: %v\n%s", err, depsOut)
	}
	for _, dep := range strings.Split(strings.TrimSpace(string(depsOut)), "\n") {
		dep = strings.TrimSpace(dep)
		for _, bad := range []string{
			"github.com/atakang7/axon/v2/env",
			"github.com/atakang7/axon/v2/plug",
			"github.com/atakang7/axon/v2/coding",
			"github.com/atakang7/axon/v2/voice",
			"tailscale",
		} {
			if dep == bad || strings.HasPrefix(dep, bad+"/") || strings.Contains(strings.ToLower(dep), "tailscale") {
				t.Errorf("standalone runtime binary pulls in forbidden dependency %q", dep)
			}
		}
	}

	// 2. Compile and execute the tiny binary.
	bin := filepath.Join(dir, "tiny")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	buildCmd := exec.Command("go", "build", "-o", bin, mainPath)
	buildCmd.Dir = repoRoot
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build tiny runtime program: %v\n%s", err, out)
	}

	work := filepath.Join(dir, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	runCmd := exec.Command(bin, work)
	runOut, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run tiny runtime program: %v\n%s", err, runOut)
	}
	var got struct {
		Reply  string   `json:"reply"`
		Tools  []string `json:"tools"`
		System string   `json:"system"`
	}
	if err := json.Unmarshal(runOut, &got); err != nil {
		t.Fatalf("parse tiny program output %q: %v", runOut, err)
	}
	if got.Reply != "ok" {
		t.Fatalf("reply = %q, want ok", got.Reply)
	}
	for _, name := range got.Tools {
		if strings.HasPrefix(name, "env_") {
			t.Errorf("agent without device tools still exposes %q", name)
		}
	}
	for _, tok := range []string{"env_exec", "env_list", "env_put", "env_fetch", "env_output"} {
		if strings.Contains(got.System, tok) {
			t.Errorf("agent without device tools mentions %q in system prompt", tok)
		}
	}
}
