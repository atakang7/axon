package home

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/acp"
)

// FleetClient is the Fleet of a daemon, spoken to over ACP at ACPPath.
type FleetClient struct {
	BaseURL string
	HTTP    *http.Client // carries the caller's key
	Machine string       // the machine the daemon at BaseURL passes it on to; empty is its own

	seq atomic.Int64
}

func (c *FleetClient) url() string {
	u := strings.TrimRight(c.BaseURL, "/") + ACPPath
	if c.Machine != "" {
		u += "?machine=" + url.QueryEscape(c.Machine)
	}
	return u
}

func (c *FleetClient) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (c *FleetClient) call(ctx context.Context, method string, params, out any) error {
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return err
		}
		rawParams = b
	}
	id := fmt.Sprintf("%d", c.seq.Add(1))
	payload, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Method  string          `json:"method"`
		Params  json.RawMessage `json:"params,omitempty"`
	}{"2.0", json.RawMessage(id), method, rawParams})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url(), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("axon %s: %d %s", method, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	var rpcResp struct {
		Result json.RawMessage `json:"result"`
		Error  *acp.Error      `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		return err
	}
	if rpcResp.Error != nil {
		return meant(rpcResp.Error)
	}
	if out != nil && len(rpcResp.Result) > 0 && string(rpcResp.Result) != "null" {
		return json.Unmarshal(rpcResp.Result, out)
	}
	return nil
}

func (c *FleetClient) List(ctx context.Context) ([]AgentState, error) {
	var back struct {
		Meta struct {
			Axon struct {
				Agents []AgentState `json:"agents"`
			} `json:"axon"`
		} `json:"_meta"`
	}
	if err := c.call(ctx, acp.MethodList, struct{}{}, &back); err != nil {
		return nil, err
	}
	return back.Meta.Axon.Agents, nil
}

func (c *FleetClient) Get(ctx context.Context, agentID string) (AgentState, error) {
	var out AgentState
	err := c.call(ctx, "_axon/get", map[string]any{"sessionId": agentID}, &out)
	return out, err
}

func (c *FleetClient) Spawn(ctx context.Context, spec SpawnSpec) (AgentState, error) {
	meta, err := json.Marshal(map[string]any{"axon": map[string]any{"spec": spec}})
	if err != nil {
		return AgentState{}, err
	}
	var opened acp.Opened
	if err := c.call(ctx, acp.MethodNew, acp.Open{Cwd: spec.Cwd, MCPServers: []acp.MCPServer{}, Meta: meta}, &opened); err != nil {
		return AgentState{}, err
	}
	var back struct {
		Axon struct {
			Agent AgentState `json:"agent"`
		} `json:"axon"`
	}
	if err := json.Unmarshal(opened.Meta, &back); err != nil {
		return AgentState{}, err
	}
	return back.Axon.Agent, nil
}

func (c *FleetClient) Send(ctx context.Context, agentID string, req SendRequest) (SendResult, error) {
	meta, err := json.Marshal(map[string]any{"axon": map[string]any{"mode": req.Mode}})
	if err != nil {
		return SendResult{}, err
	}
	var blocks []acp.Block
	if req.Prompt != "" {
		blocks = []acp.Block{acp.Text(req.Prompt)}
	}
	var done acp.Done
	if err := c.call(ctx, acp.MethodPrompt, acp.Prompt{SessionID: agentID, Prompt: blocks, Meta: meta}, &done); err != nil {
		return SendResult{}, err
	}
	var back struct {
		Axon struct {
			Send SendResult `json:"send"`
		} `json:"axon"`
	}
	if err := json.Unmarshal(done.Meta, &back); err != nil {
		return SendResult{}, err
	}
	return back.Axon.Send, nil
}

func (c *FleetClient) Interrupt(ctx context.Context, agentID string) error {
	return c.call(ctx, acp.MethodCancel, map[string]any{"sessionId": agentID}, nil)
}

func (c *FleetClient) Configure(ctx context.Context, agentID string, patch ConfigPatch) (AgentState, error) {
	var out AgentState
	err := c.call(ctx, "_axon/configure", map[string]any{"sessionId": agentID, "patch": patch}, &out)
	return out, err
}

func (c *FleetClient) Stop(ctx context.Context, agentID string) error {
	if agentID == "" {
		agentID = "all"
	}
	return c.call(ctx, acp.MethodClose, map[string]any{"sessionId": agentID}, nil)
}

func (c *FleetClient) Subscribe(ctx context.Context) (<-chan FleetEvent, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url(), nil)
	if err != nil {
		return nil, err
	}
	streamClient := &http.Client{Transport: c.client().Transport}
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("axon ACP SSE: %s", resp.Status)
	}
	ch := make(chan FleetEvent, 64)
	go func() {
		defer close(ch)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 4096), 1<<20)
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data: ") {
				continue
			}
			var note struct {
				Method string     `json:"method"`
				Params FleetEvent `json:"params"`
			}
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &note) == nil && note.Method == "_axon/event" {
				select {
				case ch <- note.Params:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return ch, nil
}

// What a daemon answers, beside the protocol's own codes.
const (
	CodeNotFound     = -32001
	CodeAlreadyEnded = -32003
	CodeEmptyPrompt  = -32004
)

// meant turns such a code back into its error.
func meant(ae *acp.Error) error {
	switch ae.Code {
	case CodeNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, ae.Message)
	case CodeAlreadyEnded:
		return fmt.Errorf("%w: %s", ErrAlreadyEnded, ae.Message)
	case CodeEmptyPrompt:
		return fmt.Errorf("%w: %s", ErrEmptyPrompt, ae.Message)
	}
	return ae
}
