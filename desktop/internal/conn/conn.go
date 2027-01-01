// Package conn connects Axon Desktop to Axon daemons using Desktop's own key
// (client.As(node.App, "desktop")) over mTLS HTTPS.
package conn

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/policy"
	"github.com/atakang7/axon/v2/daemon/relay"
	"github.com/atakang7/axon/v2/daemon/roster"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/datadir"
)

// Manifest returns Axon Desktop's declared manifest. Desktop never grants
// itself rights; it joins a Hub by requesting approval for this manifest.
func Manifest() hub.Manifest {
	return policy.DesktopManifest()
}

// QuestionView is a permission question waiting on a daemon, flattened for UI display.
type QuestionView struct {
	Seq        uint64       `json:"seq"`
	Machine    string       `json:"machine"`
	Addr       string       `json:"addr"`
	QuestionID string       `json:"question_id"`
	Agent      string       `json:"agent"`
	Title      string       `json:"title"`
	Who        string       `json:"who"`
	What       string       `json:"what"`
	Where      string       `json:"where"`
	Capability string       `json:"capability"`
	Options    []acp.Answer `json:"options"`
}

// MachineView is one discovered Axon daemon together with its live agents,
// open permission questions, and machine rules.
type MachineView struct {
	Name         string             `json:"name"`
	Addr         string             `json:"addr"`
	OS           string             `json:"os"`
	Arch         string             `json:"arch"`
	Folder       string             `json:"folder,omitempty"`
	Trusted      bool               `json:"trusted"`
	Waiting      bool               `json:"waiting"`
	Online       bool               `json:"online"`
	JoinRequired bool               `json:"join_required,omitempty"`
	Error        string             `json:"error,omitempty"`
	Agents       []roster.AgentCard `json:"agents"`
	Questions    []QuestionView     `json:"questions"`
	Rules        map[string]string  `json:"rules"`
	RulesVersion int                `json:"rules_version"`
}

// RelayUpdate is emitted when a daemon's /v1/relay/events stream reports a new
// permission question or an answered question.
type RelayUpdate struct {
	Type       string        `json:"type"` // "question" or "answered"
	Machine    string        `json:"machine"`
	Addr       string        `json:"addr"`
	QuestionID string        `json:"question_id"`
	Question   *QuestionView `json:"question,omitempty"`
}

// Client talks to one or more Axon daemons using Desktop's own app key.
type Client struct {
	Keys   *trust.Keys
	Envs   *client.Envs
	HubDir string
}

// New creates a Desktop connection client backed by client.As(node.App, "desktop").
// Extra daemon addresses may be supplied via AXON_ENVS (comma-separated host:port).
func New() (*Client, error) {
	keys := client.As(node.App, "desktop")
	if keys == nil {
		return nil, errors.New("desktop key unavailable: failed to open machine key store")
	}
	return NewWithKeys(keys, envAddrs(), filepath.Join(datadir.Config(), "hub")), nil
}

// NewWithKeys creates a Client with explicit keys, extra daemon addresses, and Hub directory.
func NewWithKeys(keys *trust.Keys, extraAddrs []string, hubDir string) *Client {
	return &Client{
		Keys:   keys,
		Envs:   &client.Envs{Keys: keys, Addrs: extraAddrs},
		HubDir: hubDir,
	}
}

func envAddrs() []string {
	raw := strings.TrimSpace(os.Getenv("AXON_ENVS"))
	if raw == "" || strings.EqualFold(raw, "off") {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if a := strings.TrimSpace(part); a != "" {
			out = append(out, a)
		}
	}
	return out
}

// Discover probes local and known daemons and returns each machine's live agents,
// pending permission questions, and rules.
func (c *Client) Discover(ctx context.Context) []MachineView {
	if c == nil || c.Envs == nil {
		return nil
	}
	statuses := c.Envs.Discover(ctx)
	views := make([]MachineView, len(statuses))
	var wg sync.WaitGroup
	for i, st := range statuses {
		views[i] = MachineView{
			Name:      st.Name,
			Addr:      st.Addr,
			OS:        st.OS,
			Arch:      st.Arch,
			Folder:    st.Folder,
			Trusted:   st.Trusted(),
			Waiting:   st.Waiting,
			Online:    true,
			Agents:    []roster.AgentCard{},
			Questions: []QuestionView{},
			Rules:     map[string]string{},
		}
		if !st.Trusted() || st.Waiting {
			continue
		}
		wg.Add(1)
		go func(idx int, status client.Status) {
			defer wg.Done()
			v := &views[idx]
			var errs []string
			if agents, err := c.Agents(ctx, status.Addr); err == nil {
				v.Agents = agents
			} else {
				errs = append(errs, "agents: "+err.Error())
			}
			if qs, err := c.Questions(ctx, status.Addr, status.Name); err == nil {
				v.Questions = qs
			} else {
				if isForbidden(err) {
					v.JoinRequired = true
				}
				errs = append(errs, "questions: "+err.Error())
			}
			if m, err := c.Rules(ctx, status.Addr); err == nil {
				if m.Rules != nil {
					v.Rules = m.Rules
				}
				v.RulesVersion = m.Version
			} else {
				if isForbidden(err) {
					v.JoinRequired = true
				}
				errs = append(errs, "rules: "+err.Error())
			}
			if len(errs) > 0 {
				v.Error = strings.Join(errs, "; ")
			}
		}(i, st)
	}
	wg.Wait()
	return views
}

// Agents fetches GET /agents from the daemon at addr.
func (c *Client) Agents(ctx context.Context, addr string) ([]roster.AgentCard, error) {
	var agents []roster.AgentCard
	if err := c.doJSON(ctx, http.MethodGet, addr, "/agents", nil, &agents); err != nil {
		return nil, err
	}
	if agents == nil {
		agents = []roster.AgentCard{}
	}
	sort.Slice(agents, func(i, j int) bool { return agents[i].ID < agents[j].ID })
	return agents, nil
}

// Questions fetches GET /v1/relay/questions from the daemon at addr.
func (c *Client) Questions(ctx context.Context, addr, machineName string) ([]QuestionView, error) {
	var events []relay.Event
	if err := c.doJSON(ctx, http.MethodGet, addr, "/v1/relay/questions", nil, &events); err != nil {
		return nil, err
	}
	out := make([]QuestionView, 0, len(events))
	for _, ev := range events {
		out = append(out, eventToQuestion(ev, machineName, addr))
	}
	return out, nil
}

// Answer posts an answer (allow_once, allow_always, or reject_once) to /v1/relay/answer.
func (c *Client) Answer(ctx context.Context, addr, questionID, optionID string) error {
	switch optionID {
	case "allow_once", "allow_always", "reject_once":
	default:
		return fmt.Errorf("invalid option_id %q: must be allow_once, allow_always, or reject_once", optionID)
	}
	return c.doJSON(ctx, http.MethodPost, addr, "/v1/relay/answer", relay.Answer{
		QuestionID: questionID,
		OptionID:   optionID,
	}, nil)
}

// Rules fetches GET /v1/rules from the daemon at addr.
func (c *Client) Rules(ctx context.Context, addr string) (hub.Manifest, error) {
	var m hub.Manifest
	err := c.doJSON(ctx, http.MethodGet, addr, "/v1/rules", nil, &m)
	return m, err
}

// SetRule posts a rule change (free, ask, or never) to POST /v1/rules.
func (c *Client) SetRule(ctx context.Context, addr, door, who, rule string) (hub.Manifest, error) {
	switch strings.ToLower(strings.TrimSpace(rule)) {
	case "free", "ask", "never":
	default:
		return hub.Manifest{}, fmt.Errorf("invalid rule %q: must be free, ask, or never", rule)
	}
	var m hub.Manifest
	err := c.doJSON(ctx, http.MethodPost, addr, "/v1/rules", map[string]string{
		"door": strings.TrimSpace(door),
		"who":  strings.TrimSpace(who),
		"rule": strings.ToLower(strings.TrimSpace(rule)),
	}, &m)
	return m, err
}

// StreamEvents follows /v1/relay/events on addr and forwards permission questions
// and answered notices until ctx is cancelled.
func (c *Client) StreamEvents(ctx context.Context, addr, machineName string, onUpdate func(RelayUpdate)) error {
	rc := &relay.Client{
		BaseURL:    trust.URL(addr),
		HTTP:       c.Keys.Client(0),
		RetryDelay: 500 * time.Millisecond,
	}
	return rc.Stream(ctx, 0, func(ev relay.Event) {
		switch ev.Method {
		case acp.MethodAsk:
			qv := eventToQuestion(ev, machineName, addr)
			onUpdate(RelayUpdate{
				Type:       "question",
				Machine:    machineName,
				Addr:       addr,
				QuestionID: ev.QuestionID,
				Question:   &qv,
			})
		case relay.MethodAnswered:
			onUpdate(RelayUpdate{
				Type:       "answered",
				Machine:    machineName,
				Addr:       addr,
				QuestionID: ev.QuestionID,
			})
		}
	})
}

// HubStatus reports whether a local Hub exists and whether app:desktop is a member.
type HubStatus struct {
	HasHub  bool   `json:"has_hub"`
	Member  bool   `json:"member"`
	Pending bool   `json:"pending"`
	ReqID   string `json:"req_id,omitempty"`
}

// HubJoinStatus checks if a Hub directory exists and whether Desktop is already approved.
func (c *Client) HubJoinStatus() HubStatus {
	if c == nil || c.HubDir == "" {
		return HubStatus{}
	}
	if _, err := os.Stat(filepath.Join(c.HubDir, "hub-state.json")); err != nil {
		return HubStatus{}
	}
	h, err := hub.Open(c.HubDir, "hub")
	if err != nil {
		return HubStatus{}
	}
	_, ok := h.Get(Manifest().Key())
	return HubStatus{HasHub: true, Member: ok}
}

// RequestHubJoin submits a join request for Desktop's manifest to the local Hub.
// Desktop never approves itself; a trusted device or `axon hub` approver must approve it.
func (c *Client) RequestHubJoin() (hub.PendingRequest, error) {
	if c == nil || c.HubDir == "" {
		return hub.PendingRequest{}, errors.New("no Hub directory configured")
	}
	if _, err := os.Stat(filepath.Join(c.HubDir, "hub-state.json")); err != nil {
		return hub.PendingRequest{}, errors.New("no Hub initialized on this machine")
	}
	h, err := hub.Open(c.HubDir, "hub")
	if err != nil {
		return hub.PendingRequest{}, err
	}
	if _, ok := h.Get(Manifest().Key()); ok {
		return hub.PendingRequest{}, nil
	}
	return h.RequestJoin(Manifest())
}

type statusError struct {
	Code int
	Msg  string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Code, e.Msg)
}

func isForbidden(err error) bool {
	var se *statusError
	return errors.As(err, &se) && se.Code == http.StatusForbidden
}

func (c *Client) doJSON(ctx context.Context, method, addr, path string, in, out any) error {
	if c == nil || c.Keys == nil {
		return errors.New("desktop keys not initialized")
	}
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, trust.URL(addr)+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := c.Keys.Client(12 * time.Second)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 300 {
		return &statusError{Code: resp.StatusCode, Msg: strings.TrimSpace(string(raw))}
	}
	if out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func eventToQuestion(ev relay.Event, machineName, addr string) QuestionView {
	var q acp.Question
	_ = json.Unmarshal(ev.Params, &q)
	var pq policy.Question
	if len(q.ToolCall.RawInput) > 0 {
		_ = json.Unmarshal(q.ToolCall.RawInput, &pq)
	}
	where := pq.Where
	if where == "" {
		where = machineName
	}
	who := pq.Who
	if who == "" {
		who = ev.Agent
	}
	what := pq.What
	if what == "" {
		what = q.ToolCall.Title
	}
	opts := q.Options
	if len(opts) == 0 {
		opts = []acp.Answer{
			{ID: "allow_once", Name: "Once", Kind: "allow_once"},
			{ID: "allow_always", Name: "Always", Kind: "allow_always"},
			{ID: "reject_once", Name: "No", Kind: "reject_once"},
		}
	}
	return QuestionView{
		Seq:        ev.Seq,
		Machine:    machineName,
		Addr:       addr,
		QuestionID: ev.QuestionID,
		Agent:      ev.Agent,
		Title:      q.ToolCall.Title,
		Who:        who,
		What:       what,
		Where:      where,
		Capability: pq.Capability,
		Options:    opts,
	}
}
