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

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/daemon/control"
)

// AntigravityDriver connects directly to the local Antigravity Language Server's
// Connect HTTP+JSON ConversationService (`product.v1.ConversationService`),
// allowing Axon Voice to start and monitor local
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
			Available: false,
			Detail:    "set ANTIGRAVITY_LS_ADDRESS to attach local Antigravity ConversationService",
		}
	}
	return RunnerInfo{
		Kind:      "antigravity",
		Label:     "Antigravity",
		Available: true,
		Detail:    "Connect HTTP+JSON @ " + addr,
	}
}

func (d *AntigravityDriver) Open(_ context.Context, spec home.SpawnSpec, sessionID string) (control.WorkerHandle, error) {
	addr, csrf, proj := d.endpoint()
	if addr == "" {
		return nil, errors.New("antigravity runner unavailable: ANTIGRAVITY_LS_ADDRESS is not set")
	}
	convID := ""
	if !strings.HasPrefix(sessionID, "worker-") && strings.TrimSpace(sessionID) != "" {
		convID = strings.TrimSpace(sessionID)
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
		convID:    convID,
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

	mu     sync.Mutex
	convID string
	cancel context.CancelFunc
}

func (h *antigravityHandle) PID() int { return os.Getpid() }

func (h *antigravityHandle) Step(ctx context.Context, prompt string, onTool func(string)) (string, error) {
	sctx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	h.cancel = cancel
	model := h.model
	title := h.title
	h.mu.Unlock()
	defer func() {
		cancel()
		h.mu.Lock()
		h.cancel = nil
		h.mu.Unlock()
	}()

	if model == "" {
		model = "pro"
	}
	createReq := map[string]any{
		"model":  model,
		"tags":   []string{"axon"},
		"prompt": []map[string]string{{"text": prompt}},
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
	if err := h.rpc(sctx, "CreateConversation", createReq, &created); err != nil {
		return "", err
	}
	cid := strings.TrimSpace(created.Conversation.ID)
	if cid == "" {
		return "", errors.New("antigravity: CreateConversation returned empty conversation ID")
	}
	h.mu.Lock()
	h.convID = cid
	h.mu.Unlock()

	if onTool != nil {
		onTool("antigravity:" + cid)
		defer onTool("")
	}

	// Poll GetConversation until runState settles to RUN_STATE_IDLE.
	seenRunning := false
	idleTicks := 0
	for {
		select {
		case <-sctx.Done():
			return "", context.Canceled
		case <-time.After(h.pollEvery):
		}
		var got struct {
			State struct {
				Summary  string `json:"summary"`
				RunState string `json:"runState"`
			} `json:"state"`
		}
		if err := h.rpc(sctx, "GetConversation", map[string]string{"conversationId": cid}, &got); err != nil {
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
				return sum, nil
			}
		}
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

func (h *antigravityHandle) Interrupt() bool {
	h.mu.Lock()
	c := h.cancel
	h.mu.Unlock()
	if c != nil {
		c()
		return true
	}
	return false
}

func (h *antigravityHandle) Configure(patch home.ConfigPatch) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if patch.Model != nil {
		h.model = *patch.Model
	}
	return nil
}

func (h *antigravityHandle) Close() error {
	h.Interrupt()
	return nil
}
