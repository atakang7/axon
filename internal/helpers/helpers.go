// Package helpers runs the programs that give an agent more tools, such as a
// browser. They speak the Model Context Protocol (MCP): one JSON message per
// line over their input and output. A helper that dies is started again by the
// next call that needs it, and a call can always be given up.
package helpers

import (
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
	"time"

	"github.com/atakang7/axon/v2/internal/netx"
	"github.com/atakang7/axon/v2/internal/node"
	"github.com/atakang7/axon/v2/internal/proctree"
	"github.com/atakang7/axon/v2/internal/tool"
)

// Server says how a helper is started.
type Server struct {
	Command    string
	Args       []string
	Env        []string // Optional KEY=VALUE environment variables
	IsolateEnv bool     // Strip API keys, tokens and secrets from subprocess environment
	Optional   bool     // A failed start or a tool name already taken costs only that, not the agent
}

// Label names the server without its other arguments, which may hold keys.
func (s Server) Label() string {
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

// Tool is something a helper can do.
type Tool struct {
	tool.Def
	Call func(ctx context.Context, args json.RawMessage) (string, error)
}

// PictureSaved comes before the file name of a picture a tool answered with; a
// "]" comes after it.
const PictureSaved = "[screenshot saved to "

// startLimit is how long a server may take to say what it can do.
const startLimit = 15 * time.Second

// Helper keeps one server at hand.
type Helper struct {
	cfg    Server
	ctx    context.Context // ends with Close
	cancel context.CancelFunc
	mu     sync.Mutex
	client *client
}

// Start runs the server and returns it with the tools it offers.
func Start(cfg Server) (*Helper, []Tool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), startLimit)
	defer cancel()
	c, err := open(ctx, cfg)
	if err != nil {
		return nil, nil, err
	}
	h := &Helper{cfg: cfg, client: c}
	h.ctx, h.cancel = context.WithCancel(context.Background())
	tools, err := h.tools(ctx)
	if err != nil {
		h.Close()
		return nil, nil, err
	}
	return h, tools, nil
}

// tools asks for all the server can do, page by page.
func (h *Helper) tools(ctx context.Context) ([]Tool, error) {
	var all []Tool
	params := map[string]any{}
	for {
		raw, err := h.client.call(ctx, "tools/list", params)
		if err != nil {
			return nil, fmt.Errorf("mcp tools/list: %w", err)
		}
		var page struct {
			Tools []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
			Next string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &page); err != nil {
			return nil, fmt.Errorf("mcp parse tools/list: %w", err)
		}
		for _, t := range page.Tools {
			if t.InputSchema == nil {
				t.InputSchema = map[string]any{"type": "object"}
			}
			all = append(all, Tool{
				Def: tool.Def{Name: t.Name, Description: t.Description, Parameters: t.InputSchema},
				Call: func(ctx context.Context, args json.RawMessage) (string, error) {
					return h.use(ctx, t.Name, args)
				},
			})
		}
		if page.Next == "" || page.Next == params["cursor"] {
			return all, nil
		}
		params["cursor"] = page.Next
	}
}

// use calls one tool.
func (h *Helper) use(ctx context.Context, name string, args json.RawMessage) (string, error) {
	given := map[string]any{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &given); err != nil {
			return "", fmt.Errorf("invalid json args: %w", err)
		}
		if given == nil { // null
			given = map[string]any{}
		}
	}
	raw, fresh, err := h.call(ctx, "tools/call", map[string]any{"name": name, "arguments": given})
	if err != nil {
		return "", err
	}
	said, failed, err := read(raw)
	if err != nil {
		return "", err
	}
	if fresh {
		said = strings.TrimSuffix("["+h.cfg.Label()+" had stopped and was started again: whatever it had open is gone]\n"+said, "\n")
	}
	if failed {
		return "", fmt.Errorf("mcp tool error: %s", said)
	}
	return said, nil
}

// read turns a tool's answer into words. Pictures are saved and named.
func read(raw json.RawMessage) (said string, failed bool, err error) {
	var answer struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			Data     string `json:"data"`
			MimeType string `json:"mimeType"`
			URI      string `json:"uri"`
			Resource struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			} `json:"resource"`
		} `json:"content"`
		Structured json.RawMessage `json:"structuredContent"`
		IsError    bool            `json:"isError"`
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		return "", false, fmt.Errorf("invalid mcp result: %w", err)
	}
	var parts []string
	for _, c := range answer.Content {
		switch {
		case c.Type == "text":
			parts = append(parts, c.Text)
		case c.Type == "image":
			parts = append(parts, savePicture(c.Data, c.MimeType))
		case c.Type == "resource" && c.Resource.Text != "":
			parts = append(parts, c.Resource.Text)
		case c.Type == "resource_link":
			parts = append(parts, c.URI)
		default:
			parts = append(parts, "["+strings.TrimSpace(c.Type+" "+c.Resource.URI)+" left out: it cannot be read here]")
		}
	}
	if len(parts) == 0 && len(answer.Structured) > 0 && string(answer.Structured) != "null" {
		parts = append(parts, string(answer.Structured))
	}
	return strings.Join(parts, "\n"), answer.IsError, nil
}

// savePicture keeps a picture in a file and says where.
func savePicture(data, kind string) string {
	raw, err := base64.StdEncoding.DecodeString(data)
	if err == nil && len(raw) == 0 {
		err = errors.New("it is empty")
	}
	if err != nil {
		return "[a picture came but cannot be read: " + err.Error() + "]"
	}
	ext := ".png"
	if strings.Contains(kind, "jpeg") {
		ext = ".jpg"
	} else if strings.Contains(kind, "webp") {
		ext = ".webp"
	}
	f, err := os.CreateTemp("", "axon-browser-*"+ext)
	if err != nil {
		return "[a picture came but could not be saved: " + err.Error() + "]"
	}
	_, err = f.Write(raw)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(f.Name())
		return "[a picture came but could not be saved: " + err.Error() + "]"
	}
	return PictureSaved + f.Name() + "]"
}

// errNotSent marks a request that never reached the server whole, so it is
// safe to send again.
var errNotSent = errors.New("the request could not be handed over")

// alive returns a running client. fresh says it was started just now.
func (h *Helper) alive(ctx context.Context) (c *client, fresh bool, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.ctx.Err() != nil {
		return nil, false, fmt.Errorf("mcp server %q is closed", h.cfg.Label())
	}
	select {
	case <-h.client.done:
	default:
		return h.client, false, nil
	}
	h.client.Close()
	ctx, cancel := context.WithTimeout(ctx, startLimit)
	defer cancel()
	defer context.AfterFunc(h.ctx, cancel)()
	c, err = open(ctx, h.cfg)
	if err != nil {
		return nil, false, fmt.Errorf("mcp server %q had stopped and does not start again: %w", h.cfg.Label(), err)
	}
	h.client = c
	return c, true, nil
}

// call asks the server, started again if it had died. A request it died over
// is not repeated: it may have been carried out.
func (h *Helper) call(ctx context.Context, method string, params any) (res json.RawMessage, fresh bool, err error) {
	for range 2 {
		var c *client
		var now bool
		if c, now, err = h.alive(ctx); err != nil {
			return nil, fresh, err
		}
		fresh = fresh || now
		if res, err = c.call(ctx, method, params); !errors.Is(err, errNotSent) {
			return res, fresh, err
		}
		c.Close()
	}
	return res, fresh, err
}

// Close stops the server for good. Idempotent.
func (h *Helper) Close() error {
	h.cancel()
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.client.Close()
}

// client is one running server and the talk with it.
type client struct {
	cmd     *exec.Cmd
	group   *proctree.Group
	stderr  *node.BoundedBuffer
	name    string
	stdin   io.WriteCloser
	writing sync.Mutex    // one message at a time
	done    chan struct{} // closed when the server says no more
	close   sync.Once

	mu      sync.Mutex
	last    int64
	waiting map[int64]chan message
}

// message is what either side writes, whole on one line. With a method and an
// id it asks, with only a method it tells, with only an id it answers.
type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *failure        `json:"error,omitempty"`
}

type failure struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// open runs the server and completes the handshake.
func open(ctx context.Context, cfg Server) (*client, error) {
	cmd := exec.Command(cfg.Command, cfg.Args...)
	if cfg.IsolateEnv {
		cmd.Env = append(cleanSystemEnv(), cfg.Env...)
	} else if len(cfg.Env) > 0 {
		cmd.Env = append(cmd.Environ(), cfg.Env...)
	}
	cmd.WaitDelay = 2 * time.Second // something it started may hold its output open
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp stdout: %w", err)
	}
	stderr := node.NewBoundedBuffer(8 << 10)
	cmd.Stderr = stderr
	group, err := proctree.Start(cmd)
	if err != nil {
		return nil, fmt.Errorf("mcp start %q: %w", cfg.Command, err)
	}
	c := &client{cmd: cmd, group: group, stderr: stderr, name: cfg.Command, stdin: stdin,
		waiting: map[int64]chan message{}, done: make(chan struct{})}
	go c.listen(stdout)

	if _, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "axon", "version": "1.0.0"},
	}); err != nil {
		c.Close()
		return nil, fmt.Errorf("mcp initialize: %w", err)
	}
	_ = c.send(ctx, message{Method: "notifications/initialized"})
	return c, nil
}

// listen hands every answer to the call that waits for it, until the server
// says no more.
func (c *client) listen(out io.Reader) {
	defer close(c.done)
	sc := netx.Lines(out)
	for sc.Scan() {
		var m message
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue // not every program keeps its output clean
		}
		if m.Method != "" {
			// A server asks too, and counts its questions from one as we do.
			if len(m.ID) > 0 {
				reply := message{ID: m.ID, Error: &failure{Code: -32601, Message: "not supported"}}
				if m.Method == "ping" {
					reply.Error, reply.Result = nil, json.RawMessage("{}")
				}
				go func() { _ = c.send(context.Background(), reply) }()
			}
			continue
		}
		var id int64
		if json.Unmarshal(m.ID, &id) != nil {
			continue
		}
		c.mu.Lock()
		waits := c.waiting[id]
		delete(c.waiting, id)
		c.mu.Unlock()
		if waits != nil {
			waits <- m
		}
	}
}

// call asks the server and waits for the answer, for ctx to end or for the
// server to stop, whichever is first.
func (c *client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	answer := make(chan message, 1)
	c.mu.Lock()
	c.last++
	id := c.last
	c.waiting[id] = answer
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, id)
		c.mu.Unlock()
	}()
	givenUp := func() error {
		if method != "initialize" { // the one call the protocol does not let us take back
			go func() {
				_ = c.send(context.Background(), message{Method: "notifications/cancelled", Params: map[string]any{"requestId": id}})
			}()
		}
		return fmt.Errorf("mcp %s cancelled: %w", method, ctx.Err())
	}

	err := c.send(ctx, message{ID: fmt.Append(nil, id), Method: method, Params: params})
	if ctx.Err() != nil {
		return nil, givenUp()
	}
	if err != nil {
		return nil, fmt.Errorf("mcp server %q: %w: %w", c.name, errNotSent, err)
	}

	var m message
	select {
	case m = <-answer:
	case <-ctx.Done():
		return nil, givenUp()
	case <-c.done:
		select {
		case m = <-answer: // its last word
		default:
			err := fmt.Errorf("mcp server %q exited before responding to %s", c.name, method)
			if why := strings.TrimSpace(c.stderr.String()); why != "" {
				err = fmt.Errorf("%w (stderr: %s)", err, why)
			}
			if method == "tools/call" {
				err = fmt.Errorf("%w; this may or may not have been done, so check before doing it again. The next call starts the server again", err)
			}
			return nil, err
		}
	}
	if m.Error != nil {
		return nil, fmt.Errorf("%s (code: %d)", m.Error.Message, m.Error.Code)
	}
	return m.Result, nil
}

// send writes one message. A server that has stopped reading holds up neither
// ctx nor Close.
func (c *client) send(ctx context.Context, m message) error {
	m.JSONRPC = "2.0"
	line, err := json.Marshal(m)
	if err != nil {
		return err
	}
	sent := make(chan error, 1)
	go func() {
		c.writing.Lock()
		defer c.writing.Unlock()
		if ctx.Err() != nil {
			sent <- ctx.Err()
			return
		}
		_, err := c.stdin.Write(append(line, '\n'))
		sent <- err
	}()
	select {
	case err := <-sent:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		c.Close() // ends the writing, so what became of it is known
		return <-sent
	}
}

// Close ends the server and whatever it started, and waits for that.
func (c *client) Close() error {
	c.close.Do(func() {
		_ = c.group.Terminate(true)
		c.group.Close()
		_ = c.stdin.Close()
		_ = c.cmd.Wait()
		<-c.done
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
