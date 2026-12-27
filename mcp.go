package axon

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/internal/node"
)

// MCPServer configures an out-of-process Model Context Protocol server.
// The runtime will spawn it, perform the handshake, discover its tools,
// and kill the process when the agent closes.
type MCPServer struct {
	Command    string
	Args       []string
	Env        []string // Optional KEY=VALUE environment variables
	IsolateEnv bool     // Strip API keys, tokens and secrets from subprocess environment
	Optional   bool     // A failed start or a tool name already taken costs only that, not the agent
}

// label names the server without its other arguments, which may hold keys.
func (s MCPServer) label() string {
	name := filepath.Base(s.Command)
	for _, arg := range s.Args {
		if arg == "-y" || arg == "--yes" {
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			name += " " + filepath.Base(arg)
		}
		break
	}
	return name
}

// mcpClient manages a single MCP subprocess and its JSON-RPC lifecycle.
type mcpClient struct {
	cmd       *exec.Cmd
	group     *processGroup
	stderr    *node.BoundedBuffer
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

// mcpHelper keeps one server at hand: a process that died is started again by
// the next call that needs it.
type mcpHelper struct {
	cfg    MCPServer
	ctx    context.Context // ends with Close
	cancel context.CancelFunc
	mu     sync.Mutex
	client *mcpClient
}

// errNotSent marks a request that never reached the server whole, so it is
// safe to send again.
var errNotSent = errors.New("the request could not be handed over")

// alive returns a running client. fresh says it was started just now.
func (h *mcpHelper) alive(ctx context.Context) (c *mcpClient, fresh bool, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		return nil, false, fmt.Errorf("mcp server %q is closed", h.cfg.label())
	}
	select {
	case <-h.client.done:
	default:
		return h.client, false, nil
	}
	h.client.Close()
	ctx, cancel := context.WithTimeout(ctx, mcpStartLimit)
	defer cancel()
	defer context.AfterFunc(h.ctx, cancel)()
	c, err = openMCP(ctx, h.cfg)
	if err != nil {
		return nil, false, fmt.Errorf("mcp server %q had stopped and does not start again: %w", h.cfg.label(), err)
	}
	h.client = c
	return c, true, nil
}

// call asks the server, started again if it had died. A request it died over
// is not repeated: it may have been carried out.
func (h *mcpHelper) call(ctx context.Context, method string, params any) (res json.RawMessage, fresh bool, err error) {
	for range 2 {
		var c *mcpClient
		var now bool
		if c, now, err = h.alive(ctx); err != nil {
			return nil, fresh, err
		}
		fresh = fresh || now
		if res, err = c.callCtx(ctx, method, params); !errors.Is(err, errNotSent) {
			return res, fresh, err
		}
		c.Close()
	}
	return res, fresh, err
}

// Close stops the server for good. Idempotent.
func (h *mcpHelper) Close() error {
	h.cancel()
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.client.Close()
}

// mcpStartLimit is how long a server may take to answer the handshake.
const mcpStartLimit = 15 * time.Second

// openMCP spawns the server and completes the handshake.
func openMCP(ctx context.Context, cfg MCPServer) (*mcpClient, error) {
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

	stderrBuf := node.NewBoundedBuffer(8 << 10)
	cmd.Stderr = stderrBuf

	group, err := startManagedProcess(cmd)
	if err != nil {
		return nil, fmt.Errorf("mcp start %q: %w", cfg.Command, err)
	}

	client := &mcpClient{
		cmd:     cmd,
		group:   group,
		stderr:  stderrBuf,
		name:    cfg.Command,
		stdin:   stdin,
		pending: make(map[int64]chan []byte),
		done:    make(chan struct{}),
	}

	// Read loop
	go func() {
		defer close(client.done)
		sc := bufio.NewScanner(stdout)
		// MCP payloads can be large (e.g. schemas). Expand buffer up to 10MB.
		sc.Buffer(make([]byte, 64*1024), 10*1024*1024)
		for sc.Scan() {
			var resp mcpResponse
			line := sc.Bytes()
			if json.Unmarshal(line, &resp) == nil && resp.ID != 0 {
				client.pendMu.Lock()
				ch, ok := client.pending[resp.ID]
				if ok {
					delete(client.pending, resp.ID)
				}
				client.pendMu.Unlock()
				if ok {
					msg := make([]byte, len(line))
					copy(msg, line)
					ch <- msg
				}
			}
		}
	}()

	// 1. Initialize Handshake
	initParams := map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "axon",
			"version": "1.0.0",
		},
	}
	if _, err := client.callCtx(ctx, "initialize", initParams); err != nil {
		client.Close()
		return nil, fmt.Errorf("mcp initialize: %w", err)
	}

	// 2. Initialized Notification
	client.notify("notifications/initialized", nil)
	return client, nil
}

// startMCP starts the server and returns it with the tools it offers.
func startMCP(cfg MCPServer) (*mcpHelper, []Tool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), mcpStartLimit)
	defer cancel()
	client, err := openMCP(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	helper := &mcpHelper{cfg: cfg, client: client}
	helper.ctx, helper.cancel = context.WithCancel(context.Background())

	rawTools, err := client.callCtx(ctx, "tools/list", nil)
	if err != nil {
		helper.Close()
		return nil, nil, fmt.Errorf("mcp tools/list: %w", err)
	}

	var toolsResp struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(rawTools, &toolsResp); err != nil {
		helper.Close()
		return nil, nil, fmt.Errorf("mcp parse tools/list: %w", err)
	}

	// Map to Axon Tools
	var axonTools []Tool
	for _, mt := range toolsResp.Tools {
		// Capture by value for closure
		toolName := mt.Name
		schema := mt.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		axonTools = append(axonTools, Tool{
			Name:        toolName,
			Description: mt.Description,
			Schema:      schema,
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				// We must decode args into map[string]any because MCP tools/call
				// expects the params.arguments object.
				var argMap map[string]any
				if len(args) > 0 {
					if err := json.Unmarshal(args, &argMap); err != nil {
						return "", fmt.Errorf("invalid json args: %w", err)
					}
				}
				if argMap == nil {
					argMap = map[string]any{}
				}

				callParams := map[string]any{
					"name":      toolName,
					"arguments": argMap,
				}

				resRaw, fresh, err := helper.call(ctx, "tools/call", callParams)
				if err != nil {
					return "", err
				}

				var callResp struct {
					Content []struct {
						Type     string `json:"type"`
						Text     string `json:"text"`
						Data     string `json:"data"`
						MimeType string `json:"mimeType"`
					} `json:"content"`
					IsError bool `json:"isError"`
				}
				if err := json.Unmarshal(resRaw, &callResp); err != nil {
					return "", fmt.Errorf("invalid mcp result: %w", err)
				}

				var b strings.Builder
				if fresh {
					b.WriteString("[" + cfg.label() + " had stopped and was started again: whatever it had open is gone]")
				}
				for _, c := range callResp.Content {
					if c.Type == "text" {
						if b.Len() > 0 {
							b.WriteString("\n")
						}
						b.WriteString(c.Text)
					} else if c.Type == "image" && c.Data != "" {
						if raw, err := base64.StdEncoding.DecodeString(c.Data); err == nil {
							ext := ".png"
							if strings.Contains(c.MimeType, "jpeg") {
								ext = ".jpg"
							} else if strings.Contains(c.MimeType, "webp") {
								ext = ".webp"
							}
							if f, err := os.CreateTemp("", "axon-browser-*"+ext); err == nil {
								outPath := f.Name()
								_, werr := f.Write(raw)
								cerr := f.Close()
								if werr == nil && cerr == nil {
									if b.Len() > 0 {
										b.WriteString("\n")
									}
									b.WriteString(screenshotSavedPrefix + outPath + "]")
								} else {
									_ = os.Remove(outPath)
								}
							}
						}
					}
				}

				if callResp.IsError {
					return "", fmt.Errorf("mcp tool error: %s", b.String())
				}
				return b.String(), nil
			},
		})
	}

	return helper, axonTools, nil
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
		m.pendMu.Lock()
		delete(m.pending, id)
		m.pendMu.Unlock()
		return nil, fmt.Errorf("mcp server %q: %w: %w", m.name, errNotSent, err)
	}

	var respBytes []byte
	select {
	case respBytes = <-ch:
	case <-m.done:
		m.pendMu.Lock()
		delete(m.pending, id)
		m.pendMu.Unlock()
		if m.stderr != nil {
			if msg := strings.TrimSpace(m.stderr.String()); msg != "" {
				return nil, fmt.Errorf("mcp server %q exited before responding to %s (stderr: %s)%s", m.name, method, msg, unsure(method))
			}
		}
		return nil, fmt.Errorf("mcp server %q exited before responding to %s%s", m.name, method, unsure(method))
	case <-ctx.Done():
		m.pendMu.Lock()
		delete(m.pending, id)
		m.pendMu.Unlock()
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

// unsure tells what a server's death leaves open.
func unsure(method string) string {
	if method != "tools/call" {
		return ""
	}
	return "; this may or may not have been done, so check before doing it again. The next call starts the server again"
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
			_ = m.group.terminate(true)
			m.group.close()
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
