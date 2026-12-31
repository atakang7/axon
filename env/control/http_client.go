package control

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
	"time"

	"github.com/atakang7/axon/v2/internal/netx"
)

// HTTPClient implements ControlPlane over HTTP/SSE against any local or
// Tailscale axon-node daemon.
type HTTPClient struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

func (c *HTTPClient) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return netx.NewClient(netx.Options{Timeout: 10 * time.Second})
}

func (c *HTTPClient) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		if resp.StatusCode == http.StatusNotFound {
			return fmt.Errorf("%w: %s", ErrNotFound, strings.TrimSpace(string(msg)))
		}
		return fmt.Errorf("control %s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *HTTPClient) List(ctx context.Context) ([]AgentState, error) {
	var out []AgentState
	err := c.do(ctx, http.MethodGet, "/v1/agents", nil, &out)
	return out, err
}

func (c *HTTPClient) Get(ctx context.Context, agentID string) (AgentState, error) {
	var out AgentState
	err := c.do(ctx, http.MethodGet, "/v1/agents/"+url.PathEscape(agentID), nil, &out)
	return out, err
}

func (c *HTTPClient) Spawn(ctx context.Context, spec SpawnSpec) (AgentState, error) {
	var out AgentState
	err := c.do(ctx, http.MethodPost, "/v1/agents/spawn", spec, &out)
	return out, err
}

func (c *HTTPClient) Send(ctx context.Context, agentID string, req SendRequest) (SendResult, error) {
	var out SendResult
	err := c.do(ctx, http.MethodPost, "/v1/agents/"+url.PathEscape(agentID)+"/send", req, &out)
	return out, err
}

func (c *HTTPClient) Interrupt(ctx context.Context, agentID string) error {
	return c.do(ctx, http.MethodPost, "/v1/agents/"+url.PathEscape(agentID)+"/interrupt", nil, nil)
}

func (c *HTTPClient) Configure(ctx context.Context, agentID string, patch ConfigPatch) (AgentState, error) {
	var out AgentState
	err := c.do(ctx, http.MethodPatch, "/v1/agents/"+url.PathEscape(agentID)+"/config", patch, &out)
	return out, err
}

func (c *HTTPClient) Stop(ctx context.Context, agentID string) error {
	if agentID == "" {
		agentID = "all"
	}
	return c.do(ctx, http.MethodDelete, "/v1/agents/"+url.PathEscape(agentID), nil, nil)
}

func (c *HTTPClient) PublishCard(ctx context.Context, card WorkCard) (WorkCard, error) {
	var out WorkCard
	err := c.do(ctx, http.MethodPost, "/v1/cards", card, &out)
	return out, err
}

func (c *HTTPClient) ListCards(ctx context.Context, openOnly bool) ([]WorkCard, error) {
	path := "/v1/cards"
	if openOnly {
		path += "?open=1"
	}
	var out []WorkCard
	err := c.do(ctx, http.MethodGet, path, nil, &out)
	return out, err
}

func (c *HTTPClient) ReplyCard(ctx context.Context, cardID string, reply CardReply) (WorkCard, error) {
	var out WorkCard
	err := c.do(ctx, http.MethodPost, "/v1/cards/"+url.PathEscape(cardID)+"/reply", reply, &out)
	return out, err
}

// FocusedCard is the card open in Control Center right now, if any.
func (c *HTTPClient) FocusedCard(ctx context.Context) (WorkCard, bool) {
	var out struct {
		OK   bool     `json:"ok"`
		Card WorkCard `json:"card"`
	}
	err := c.do(ctx, http.MethodGet, "/v1/focus", nil, &out)
	return out.Card, err == nil && out.OK
}

func (c *HTTPClient) Subscribe(ctx context.Context) (<-chan FleetEvent, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.BaseURL, "/")+"/v1/events", nil)
	if err != nil {
		return nil, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	streamClient := netx.NewClient(netx.Options{Transport: c.client().Transport})
	resp, err := streamClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("control SSE: %s", resp.Status)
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
			var ev FleetEvent
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) == nil {
				select {
				case ch <- ev:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return ch, nil
}
