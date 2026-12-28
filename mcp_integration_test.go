package axon

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestHelperMCPServer acts as a real stdio MCP JSON-RPC subprocess when invoked
// with GO_WANT_MCP_HELPER=1 by TestMCPIntegration.
func TestHelperMCPServer(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for sc.Scan() {
		var req mcpRequest
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		if req.ID == 0 {
			continue // notification
		}
		switch req.Method {
		case "initialize":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": "2024-11-05"},
			})
		case "tools/list":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "echo_parts",
							"description": "returns multi-part text and two images",
							"inputSchema": nil, // intentionally omitted to test default schema
						},
						{
							"name":        "env_check",
							"description": "reports secret and custom env vars",
							"inputSchema": map[string]any{"type": "object"},
						},
						{
							"name":        "slow_tool",
							"description": "blocks until killed",
							"inputSchema": map[string]any{"type": "object"},
						},
						{
							"name":        "die_tool",
							"description": "exits without an answer",
						},
						{
							"name":        "big_tool",
							"description": "answers with more than 12 MB",
						},
						{
							"name":        "fail_tool",
							"description": "returns isError=true",
							"inputSchema": map[string]any{"type": "object"},
						},
					},
				},
			})
		case "tools/call":
			var p struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			raw, _ := json.Marshal(req.Params)
			_ = json.Unmarshal(raw, &p)

			switch p.Name {
			case "echo_parts":
				img := base64.StdEncoding.EncodeToString([]byte("fake-png-bytes"))
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"content": []map[string]any{
							{"type": "text", "text": "part1"},
							{"type": "text", "text": "part2"},
							{"type": "image", "mimeType": "image/png", "data": img},
							{"type": "image", "mimeType": "image/png", "data": img},
						},
					},
				})
			case "env_check":
				txt := fmt.Sprintf("secret=%s custom=%s", os.Getenv("AXON_TEST_SECRET"), os.Getenv("MCP_CUSTOM_VAL"))
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": txt}}},
				})
			case "fail_tool":
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]any{
						"isError": true,
						"content": []map[string]any{{"type": "text", "text": "boom"}},
					},
				})
			case "big_tool":
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{"content": []map[string]any{{"type": "text", "text": strings.Repeat("x", 12<<20)}}},
				})
			case "die_tool":
				os.Exit(3)
			case "slow_tool":
				time.Sleep(10 * time.Second)
			}
		}
	}
	os.Exit(0)
}

func TestMCPIntegration(t *testing.T) {
	t.Setenv("AXON_TEST_SECRET", "top-secret-value")

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	client, tools, err := startMCP(MCPServer{
		Command:    exe,
		Args:       []string{"-test.run=^TestHelperMCPServer$"},
		Env:        []string{"GO_WANT_MCP_HELPER=1", "MCP_CUSTOM_VAL=hello"},
		IsolateEnv: true,
	})
	if err != nil {
		t.Fatalf("startMCP: %v", err)
	}
	defer client.Close()

	byName := map[string]Tool{}
	for _, tl := range tools {
		byName[tl.Name] = tl
	}

	// 1. Nil inputSchema was defaulted so Agent.New accepts the tool
	echoTool, ok := byName["echo_parts"]
	if !ok || echoTool.Schema == nil {
		t.Fatalf("echo_parts missing or nil schema: %+v", echoTool)
	}

	// 2. Multi-part text joined with newline + 2 distinct temp image files (and empty/null args default to {})
	if _, err := echoTool.Fn(context.Background(), nil); err != nil {
		t.Fatalf("echo_parts with nil args: %v", err)
	}
	if _, err := echoTool.Fn(context.Background(), json.RawMessage(`null`)); err != nil {
		t.Fatalf("echo_parts with null args: %v", err)
	}
	out, err := echoTool.Fn(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("echo_parts: %v", err)
	}
	if !strings.Contains(out, "part1\npart2") {
		t.Fatalf("expected newline-separated text parts, got %q", out)
	}
	// Extract both saved screenshot paths and verify they are distinct & exist
	var savedPaths []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, screenshotSavedPrefix) && strings.HasSuffix(line, "]") {
			p := strings.TrimSuffix(strings.TrimPrefix(line, screenshotSavedPrefix), "]")
			savedPaths = append(savedPaths, p)
			defer os.Remove(p)
		}
	}
	if len(savedPaths) != 2 || savedPaths[0] == savedPaths[1] {
		t.Fatalf("expected 2 unique image files, got %v", savedPaths)
	}

	// 3. IsolateEnv strips parent secret while keeping explicit Env
	envOut, err := byName["env_check"].Fn(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("env_check: %v", err)
	}
	if envOut != "secret= custom=hello" {
		t.Fatalf("IsolateEnv check = %q, want %q", envOut, "secret= custom=hello")
	}

	// 4. isError: true surfaces as Go error
	if _, err := byName["fail_tool"].Fn(context.Background(), json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("expected mcp tool error containing boom, got %v", err)
	}

	// 5. Context cancellation returns promptly on slow tool
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := byName["slow_tool"].Fn(ctx, json.RawMessage(`{}`)); err == nil {
		t.Fatalf("expected cancellation error for slow_tool")
	}

	// 6. Close is idempotent and reaps subprocess cleanly
	if err := client.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}
