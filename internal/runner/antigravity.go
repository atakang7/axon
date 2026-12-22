package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// AntigravityDriver connects directly to the local Antigravity Language Server's
// Connect HTTP+JSON ConversationService (`product.v1.ConversationService`),
// allowing Axon Cycles, Voice, and Control Center to start and monitor local
// Antigravity agent conversations seamlessly.
type AntigravityDriver struct {
	Address      string // host:port (defaults to $ANTIGRAVITY_LS_ADDRESS)
	CSRFToken    string // defaults to $ANTIGRAVITY_CSRF_TOKEN
	ProjectID    string // defaults to $ANTIGRAVITY_PROJECT_ID
	BaseFolder   string
	PollInterval time.Duration
	HTTP         *http.Client
}

func NewAntigravityDriver(baseFolder string) *AntigravityDriver {
	return &AntigravityDriver{
		BaseFolder:   baseFolder,
		PollInterval: 600 * time.Millisecond,
		HTTP:         &http.Client{Timeout: 10 * time.Second},
	}
}

func (d *AntigravityDriver) Kind() string { return "antigravity" }

func (d *AntigravityDriver) endpoint() (addr, csrf, proj string) {
	addr = strings.TrimSpace(d.Address)
	if addr == "" {
		addr = strings.TrimSpace(os.Getenv("ANTIGRAVITY_LS_ADDRESS"))
	}
	csrf = strings.TrimSpace(d.CSRFToken)
	if csrf == "" {
		csrf = strings.TrimSpace(os.Getenv("ANTIGRAVITY_CSRF_TOKEN"))
	}
	proj = strings.TrimSpace(d.ProjectID)
	if proj == "" {
		proj = strings.TrimSpace(os.Getenv("ANTIGRAVITY_PROJECT_ID"))
	}
	return addr, csrf, proj
}

func (d *AntigravityDriver) Info() RunnerInfo {
	addr, _, _ := d.endpoint()
	if addr == "" {
		return RunnerInfo{
			Kind:      "antigravity",
			Label:     "Antigravity",
			Also:      []string{"agy"},
			Available: false,
			Detail:    "set ANTIGRAVITY_LS_ADDRESS to attach local Antigravity ConversationService",
		}
	}
	return RunnerInfo{
		Kind:      "antigravity",
		Label:     "Antigravity",
		Also:      []string{"agy"},
		Available: true,
		Detail:    "Connect HTTP+JSON @ " + addr,
	}
}

func (d *AntigravityDriver) Open(_ context.Context, spec control.SpawnSpec, _ string) (control.WorkerHandle, error) {
	addr, csrf, proj := d.endpoint()
	if addr == "" {
		return nil, errors.New("antigravity runner unavailable: ANTIGRAVITY_LS_ADDRESS is not set")
	}
	dir, err := WorkDir(d.BaseFolder, spec)
	if err != nil {
		return nil, err
	}
	poll := d.PollInterval
	if poll <= 0 {
		poll = 600 * time.Millisecond
	}
	cli := d.HTTP
	if cli == nil {
		cli = &http.Client{Timeout: 10 * time.Second}
	}
	return &antigravityHandle{
		addr:      addr,
		csrf:      csrf,
		projectID: proj,
		title:     spec.Name,
		model:     spec.Model,
		dir:       dir,
		pollEvery: poll,
		http:      cli,
	}, nil
}

type antigravityHandle struct {
	addr      string
	csrf      string
	projectID string
	title     string
	model     string
	pollEvery time.Duration
	http      *http.Client

	dir string

	mu     sync.Mutex
	before string // what was asked and answered so far, as every turn is a new conversation
}

func (h *antigravityHandle) PID() int { return os.Getpid() }

func (h *antigravityHandle) Step(ctx context.Context, prompt string, onTool func(string)) (string, error) {
	h.mu.Lock()
	model := h.model
	title := h.title
	text := "Work in the folder " + h.dir + ".\n\n"
	if h.before != "" {
		text += "You already worked on this. What was said so far:\n" + h.before + "\nNow:\n"
	}
	h.mu.Unlock()
	text += prompt
	h.remember("Asked: " + prompt)

	if model == "" {
		model = "pro"
	}
	createReq := map[string]any{
		"model":  model,
		"tags":   []string{"axon"},
		"prompt": []map[string]string{{"text": text}},
	}
	if title != "" {
		createReq["title"] = title
	}
	if h.projectID != "" {
		createReq["projectId"] = h.projectID
	}

	var created struct {
		Conversation struct {
			ID string `json:"id"`
		} `json:"conversation"`
	}
	if err := h.rpc(ctx, "CreateConversation", createReq, &created); err != nil {
		return "", err
	}
	cid := strings.TrimSpace(created.Conversation.ID)
	if cid == "" {
		return "", errors.New("antigravity: CreateConversation returned empty conversation ID")
	}

	if onTool != nil {
		onTool("antigravity:" + cid)
		defer onTool("")
	}

	// Poll GetConversation until runState settles to RUN_STATE_IDLE.
	seenRunning := false
	idleTicks := 0
	for {
		select {
		case <-ctx.Done():
			return "", context.Canceled
		case <-time.After(h.pollEvery):
		}
		var got struct {
			State struct {
				Summary  string `json:"summary"`
				RunState string `json:"runState"`
			} `json:"state"`
		}
		if err := h.rpc(ctx, "GetConversation", map[string]string{"conversationId": cid}, &got); err != nil {
			return "", err
		}
		switch got.State.RunState {
		case "RUN_STATE_RUNNING":
			seenRunning = true
			idleTicks = 0
		case "RUN_STATE_IDLE", "":
			idleTicks++
			if seenRunning || idleTicks >= 2 {
				sum := strings.TrimSpace(got.State.Summary)
				if sum == "" {
					sum = fmt.Sprintf("Antigravity conversation %s finished.", cid)
				}
				h.remember("You answered: " + sum)
				return sum, nil
			}
		}
	}
}

// remember keeps the end of the talk, so a long one still fits in a prompt.
func (h *antigravityHandle) remember(line string) {
	const most = 8000
	h.mu.Lock()
	defer h.mu.Unlock()
	h.before += line + "\n"
	if n := len(h.before) - most; n > 0 {
		h.before = "…" + strings.ToValidUTF8(h.before[n:], "")
	}
}

func (h *antigravityHandle) rpc(ctx context.Context, method string, in, out any) error {
	raw, _ := json.Marshal(in)
	scheme := "http://"
	if strings.HasPrefix(h.addr, "http://") || strings.HasPrefix(h.addr, "https://") {
		scheme = ""
	}
	url := fmt.Sprintf("%s%s/product.v1.ConversationService/%s", scheme, strings.TrimRight(h.addr, "/"), method)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	if h.csrf != "" {
		req.Header.Set("x-antigravity-csrf-token", h.csrf)
	}
	resp, err := h.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("antigravity %s HTTP %d: %s", method, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if out != nil && len(body) > 0 {
		return json.Unmarshal(body, out)
	}
	return nil
}

func (h *antigravityHandle) Configure(patch control.ConfigPatch) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if patch.Model != nil {
		h.model = *patch.Model
	}
	return nil
}

func (h *antigravityHandle) Close() error {
	return nil
}
