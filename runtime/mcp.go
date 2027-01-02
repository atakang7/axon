package axon

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// boundedBuffer keeps the trailing bytes written to an MCP server's stderr
// without growing unbounded.
type boundedBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newBoundedBuffer(max int) *boundedBuffer { return &boundedBuffer{max: max} }

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// MCPServer configures an out-of-process Model Context Protocol server.
// The runtime will spawn it, perform the handshake, discover its tools,
// and kill the process when the agent closes.
type MCPServer struct {
	Command    string
	Args       []string
	Env        []string // Optional KEY=VALUE environment variables
	IsolateEnv bool     // Strip API keys, tokens and secrets from subprocess environment
	Beside     bool     // Runs beside the agent's sandbox, not in it: a program that keeps to the walls itself
}

// mcpClient manages a single MCP subprocess and its JSON-RPC lifecycle.
type mcpClient struct {
	cmd       *exec.Cmd
	group     *processGroup
	stderr    *boundedBuffer
	name      string
	stdin     io.WriteCloser
	seq       int64
	pending   map[int64]chan []byte
	done      chan struct{} // closed when stdout read loop exits
	mu        sync.Mutex    // Protects write to stdin
	pendMu    sync.Mutex    // Protects pending map
	closeOnce sync.Once
}

type mcpRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int64           `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// mcpStartTimeout bounds the handshake and the tool listing.
const mcpStartTimeout = 15 * time.Second

// startMCP spawns the server, completes the handshake, and returns the
// discovered tools.
func startMCP(r CommandRunner, cfg MCPServer) (*mcpClient, []Tool, error) {
	client, err := spawnMCP(r, cfg)
	if err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), mcpStartTimeout)
	defer cancel()
	if err := client.handshake(ctx); err != nil {
		client.Close()
		return nil, nil, err
	}
	tools, err := client.listTools(ctx)
	if err != nil {
		client.Close()
		return nil, nil, err
	}
	return client, tools, nil
}

func spawnMCP(r CommandRunner, cfg MCPServer) (*mcpClient, error) {
	cmd := exec.Command(cfg.Command, cfg.Args...)
	if cfg.IsolateEnv {
		cmd.Env = append(cleanSystemEnv(), cfg.Env...)
	} else if len(cfg.Env) > 0 {
		cmd.Env = append(cmd.Environ(), cfg.Env...)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp stdout: %w", err)
	}
	stderr := newBoundedBuffer(8 << 10)
	cmd.Stderr = stderr
	if !cfg.Beside {
		if err := enclose(r, cmd); err != nil {
			return nil, err
		}
	}
	group, err := startManagedProcess(cmd)
	if err != nil {
		return nil, fmt.Errorf("mcp start %q: %w", cfg.Command, err)
	}
	client := &mcpClient{
		cmd:     cmd,
		group:   group,
		stderr:  stderr,
		name:    cfg.Command,
		stdin:   stdin,
		pending: make(map[int64]chan []byte),
		done:    make(chan struct{}),
	}
	go client.readReplies(stdout)
	return client, nil
}

// readReplies hands each response to the call waiting for it, until the
// server closes its output.
func (m *mcpClient) readReplies(stdout io.Reader) {
	defer close(m.done)
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 10*1024*1024) // tool schemas can be large
	for sc.Scan() {
		var resp mcpResponse
		if json.Unmarshal(sc.Bytes(), &resp) != nil || resp.ID == 0 {
			continue
		}
		if ch, ok := m.forget(resp.ID); ok {
			ch <- bytes.Clone(sc.Bytes())
		}
	}
}

// forget stops waiting for a response and returns the channel it was
// expected on.
func (m *mcpClient) forget(id int64) (chan []byte, bool) {
	m.pendMu.Lock()
	defer m.pendMu.Unlock()
	ch, ok := m.pending[id]
	delete(m.pending, id)
	return ch, ok
}

func (m *mcpClient) handshake(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "axon", "version": "1.0.0"},
	}
	if _, err := m.callCtx(ctx, "initialize", params); err != nil {
		return fmt.Errorf("mcp initialize: %w", err)
	}
	// A server that died here fails the next call with its stderr.
	_ = m.notify("notifications/initialized", nil)
	return nil
}

// listTools maps the server's tools to axon tools.
func (m *mcpClient) listTools(ctx context.Context) ([]Tool, error) {
	raw, err := m.callCtx(ctx, "tools/list", nil)
	if err != nil {
		return nil, fmt.Errorf("mcp tools/list: %w", err)
	}
	var list struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, fmt.Errorf("mcp parse tools/list: %w", err)
	}
	var tools []Tool
	for _, t := range list.Tools {
		schema := t.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		tools = append(tools, Tool{
			Name:        t.Name,
			Description: t.Description,
			Schema:      schema,
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				return m.callTool(ctx, t.Name, args)
			},
		})
	}
	return tools, nil
}

// mcpContent is one part of a tool's result.
type mcpContent struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

func (m *mcpClient) callTool(ctx context.Context, name string, args json.RawMessage) (string, error) {
	// tools/call expects its arguments as an object, never null.
	arguments := map[string]any{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &arguments); err != nil {
			return "", fmt.Errorf("invalid json args: %w", err)
		}
		if arguments == nil {
			arguments = map[string]any{}
		}
	}
	raw, err := m.callCtx(ctx, "tools/call", map[string]any{"name": name, "arguments": arguments})
	if err != nil {
		return "", err
	}
	var result struct {
		Content []mcpContent `json:"content"`
		IsError bool         `json:"isError"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("invalid mcp result: %w", err)
	}
	text := mcpText(result.Content)
	if result.IsError {
		return "", fmt.Errorf("mcp tool error: %s", text)
	}
	return text, nil
}

// mcpText joins a result's parts. An image is saved to a temporary file
// and named; one that cannot be saved is left out.
func mcpText(content []mcpContent) string {
	var b strings.Builder
	line := func(s string) {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(s)
	}
	for _, c := range content {
		switch {
		case c.Type == "text":
			line(c.Text)
		case c.Type == "image" && c.Data != "":
			if path, err := saveMCPImage(c); err == nil {
				line(screenshotSavedPrefix + path + "]")
			}
		}
	}
	return b.String()
}

func saveMCPImage(c mcpContent) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(c.Data)
	if err != nil {
		return "", err
	}
	ext := ".png"
	if strings.Contains(c.MimeType, "jpeg") {
		ext = ".jpg"
	} else if strings.Contains(c.MimeType, "webp") {
		ext = ".webp"
	}
	f, err := os.CreateTemp("", "axon-browser-*"+ext)
	if err != nil {
		return "", err
	}
	_, err = f.Write(raw)
	if err := errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// callCtx sends a JSON-RPC request and waits for the response, returning
// promptly if ctx is cancelled or the MCP server exits before replying.
func (m *mcpClient) callCtx(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := atomic.AddInt64(&m.seq, 1)
	req := mcpRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params}

	ch := make(chan []byte, 1)
	m.pendMu.Lock()
	m.pending[id] = ch
	m.pendMu.Unlock()

	if err := m.send(req); err != nil {
		m.forget(id)
		return nil, err
	}

	var respBytes []byte
	select {
	case respBytes = <-ch:
	case <-m.done:
		m.forget(id)
		if m.stderr != nil {
			if msg := strings.TrimSpace(m.stderr.String()); msg != "" {
				return nil, fmt.Errorf("mcp server %q exited before responding to %s (stderr: %s)", m.name, method, msg)
			}
		}
		return nil, fmt.Errorf("mcp server %q exited before responding to %s", m.name, method)
	case <-ctx.Done():
		m.forget(id)
		_ = m.notify("notifications/cancelled", map[string]any{"requestId": id})
		return nil, fmt.Errorf("mcp %s cancelled: %w", method, ctx.Err())
	}

	var resp mcpResponse
	if err := json.Unmarshal(respBytes, &resp); err != nil {
		return nil, err
	}

	if resp.Error != nil {
		return nil, fmt.Errorf("%s (code: %d)", resp.Error.Message, resp.Error.Code)
	}
	return resp.Result, nil
}

// notify sends a JSON-RPC notification (no response expected).
func (m *mcpClient) notify(method string, params any) error {
	req := mcpRequest{JSONRPC: "2.0", Method: method, Params: params}
	return m.send(req)
}

func (m *mcpClient) send(req any) error {
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	b = append(b, '\n')

	m.mu.Lock()
	defer m.mu.Unlock()
	_, err = m.stdin.Write(b)
	return err
}

// Close kills the background process and waits for it to exit. Idempotent.
func (m *mcpClient) Close() error {
	m.closeOnce.Do(func() {
		if m.stdin != nil {
			m.mu.Lock()
			_ = m.stdin.Close()
			m.mu.Unlock()
		}
		if m.group != nil {
			_ = m.group.Terminate(true)
			m.group.Close()
		} else if m.cmd != nil && m.cmd.Process != nil {
			_ = m.cmd.Process.Kill()
		}
		if m.cmd != nil && m.cmd.Process != nil {
			if m.done != nil {
				<-m.done
			}
			_ = m.cmd.Wait()
		}
	})
	return nil
}

// cleanSystemEnv keeps only OS runtime variables required to launch local
// binaries and GUI windows, stripping API keys, OAuth tokens, and .env secrets.
func cleanSystemEnv() []string {
	allow := map[string]bool{
		"PATH": true, "PATHEXT": true, "SYSTEMROOT": true, "WINDIR": true,
		"COMSPEC": true, "TEMP": true, "TMP": true, "TMPDIR": true,
		"USERPROFILE": true, "HOME": true, "HOMEDRIVE": true, "HOMEPATH": true,
		"LOCALAPPDATA": true, "APPDATA": true, "PROGRAMFILES": true,
		"PROGRAMFILES(X86)": true, "PROGRAMW6432": true, "PROGRAMDATA": true,
		"COMMONPROGRAMFILES": true, "SYSTEMDRIVE": true, "USERNAME": true, "USER": true,
		"DISPLAY": true, "WAYLAND_DISPLAY": true, "XDG_RUNTIME_DIR": true,
		"XDG_CONFIG_HOME": true, "XDG_CACHE_HOME": true, "LANG": true, "LC_ALL": true,
	}
	var out []string
	for _, kv := range os.Environ() {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		upper := strings.ToUpper(k)
		if allow[upper] {
			out = append(out, kv)
		}
	}
	return out
}
