// Package home is this machine's Axon as an app sees it: the machines, the
// agents, the questions that wait for you, and the rules. An app needs nothing
// else of Axon. It always asks its own machine, which reaches the others.
//
// What is here only grows: a message may be added, but one that exists is never
// changed or taken away, so an app of an older release keeps working.
package home

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/key"
)

// Port is where a daemon answers when nobody said otherwise.
const Port = 19336

// Where a daemon answers what.
const (
	ACPPath       = "/v1/acp" // its agents, over ACP
	MachinesPath  = "/machines"
	AgentsPath    = "/agents"
	RulesPath     = "/v1/rules"
	QuestionsPath = "/v1/relay/questions"
	AnswerPath    = "/v1/relay/answer"
	EventsPath    = "/v1/relay/events"
	MembersPath   = "/v1/hub/members"
	JoinPath      = "/v1/hub/join"
	StatePath     = "/v1/state/report"
	StateNowPath  = "/v1/state"
	RegisterPath  = "/agents/register"
	MayPath       = "/v1/may"      // an agent asks here before it uses a tool: 204 is yes, 403 is no with the reason
	RecordsPath   = "/clickhouse/" // where an agent keeps its records
	LinePath      = "/v1/window"   // a line to one agent, which then speaks ACP
)

// LineProtocol is what a connection to LinePath is upgraded to.
const LineProtocol = "axon-acp"

// MachineHeader names the machine a call is for, by address or name, when it is
// not the one that gets it.
const MachineHeader = "X-Axon-Machine"

// JobHeader names the job a call belongs to, so a yes for one job does not ask
// again at its every step, and counts for no other job.
const JobHeader = "X-Axon-Job"

// RulesEnv is "daemon" for the agents a daemon starts: they ask it first.
const RulesEnv = "AXON_RULES"

// Use is one tool an agent is about to use, as it says so at MayPath.
type Use struct {
	Kind  string          `json:"kind"`
	Title string          `json:"title"`
	Input json.RawMessage `json:"input,omitempty"`
	Paths []string        `json:"paths,omitempty"`
	Cwd   string          `json:"cwd,omitempty"`
}

// MethodAnswered tells every app that a question is settled.
const MethodAnswered = "_axon/answered"

// callWithin is how long an answer may take that no person has to give.
const callWithin = 12 * time.Second

// ErrNoDaemon says nothing answers on this machine.
var ErrNoDaemon = errors.New("no axon daemon answers on this machine")

// Refused is a daemon's no. It carries the HTTP status and the daemon's words.
type Refused struct {
	Code int
	Said string
}

func (r *Refused) Error() string { return fmt.Sprintf("HTTP %d: %s", r.Code, r.Said) }

// IsForbidden reports whether err says this app may not do that.
func IsForbidden(err error) bool {
	var r *Refused
	return errors.As(err, &r) && r.Code == http.StatusForbidden
}

// Addr is where this machine's daemon answers: AXON_ENV_LISTEN, the address the
// daemon was told to listen on, or the default port.
func Addr() string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(os.Getenv("AXON_ENV_LISTEN")))
	if err != nil || port == "" {
		return net.JoinHostPort("127.0.0.1", strconv.Itoa(Port))
	}
	if ip := net.ParseIP(host); host == "" || (ip != nil && ip.IsUnspecified()) {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, port)
}

// MachineName is what this machine calls itself: AXON_ENV_NAME, or its host name.
func MachineName() string {
	if name := strings.TrimSpace(os.Getenv("AXON_ENV_NAME")); name != "" {
		return name
	}
	host, _ := os.Hostname()
	return strings.ToLower(host)
}

// Program is the axon command of this machine: AXON_PROGRAM, or this program.
func Program() (string, error) {
	if exe := strings.TrimSpace(os.Getenv("AXON_PROGRAM")); exe != "" {
		return exe, nil
	}
	return os.Executable()
}

// Home is one app's way to this machine's daemon.
type Home struct {
	URL  string
	HTTP *http.Client // shows the app's key, and has no time limit

	line *http.Client // shows the machine's own key
}

// Open is the way in for the app called app.
func Open(app string) (*Home, error) { return open(key.App, app) }

// OpenAgent is the way in for the agent called name.
func OpenAgent(name string) (*Home, error) { return open(key.Agent, name) }

func open(kind, name string) (*Home, error) {
	machine, err := key.LoadOrCreate(key.Dir(), MachineName())
	if err != nil {
		return nil, err
	}
	return at(Addr(), machine, kind, name)
}

// At is Open for a daemon at addr, with the key of its machine.
func At(addr string, machine *key.Identity, app string) (*Home, error) {
	return at(addr, machine, key.App, app)
}

func at(addr string, machine *key.Identity, kind, name string) (*Home, error) {
	as, err := machine.As(kind, name)
	if err != nil {
		return nil, err
	}
	return &Home{URL: "https://" + addr, HTTP: through(as, machine.Pub), line: through(machine, machine.Pub)}, nil
}

// through calls with the key as, and only whoever holds the key of this machine.
func through(as *key.Identity, machine ed25519.PublicKey) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.TLSClientConfig = &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{as.Cert},
		InsecureSkipVerify: true, // machines sign their own certificates; the key itself is checked
		VerifyConnection: func(s tls.ConnectionState) error {
			if len(s.PeerCertificates) > 0 {
				if pub, ok := s.PeerCertificates[0].PublicKey.(ed25519.PublicKey); ok && machine.Equal(pub) {
					return nil
				}
			}
			return errors.New("what answers there is not this machine's axon")
		},
	}
	return &http.Client{Transport: t}
}

// Machine is one machine with a daemon.
type Machine struct {
	Name    string   `json:"name"`
	OS      string   `json:"os"`
	Arch    string   `json:"arch"`
	Has     []string `json:"has,omitempty"`    // tools found there: git, go, node…
	Folder  string   `json:"folder,omitempty"` // the folder it offers
	Mount   string   `json:"mount,omitempty"`  // where it sees this machine's shared workspace
	Addr    string   `json:"addr,omitempty"`
	Waiting bool     `json:"waiting,omitempty"`
	Trusted bool     `json:"trusted"`
}

// Permission is what somebody asks to be allowed, in plain words. It is the
// rawInput of the tool call in an acp.Question.
type Permission struct {
	Who        string `json:"who"`
	What       string `json:"what"`
	Where      string `json:"where"`
	Capability string `json:"capability"`
	JobID      string `json:"job_id"`
	Always     string `json:"always,omitempty"`
}

// Event is one numbered update or question from a daemon.
type Event struct {
	Seq         uint64          `json:"seq"`
	Agent       string          `json:"agent"`
	Traceparent string          `json:"traceparent,omitempty"`
	Method      string          `json:"method"` // acp.MethodUpdate, acp.MethodAsk or MethodAnswered
	QuestionID  string          `json:"question_id,omitempty"`
	Params      json.RawMessage `json:"params"`
}

// Answer is what a person chose for a question.
type Answer struct {
	QuestionID string `json:"question_id"`
	OptionID   string `json:"option_id"`
}

// Member is a machine, app or agent and what it may do.
type Member struct {
	Kind    string            `json:"kind"`
	Name    string            `json:"name"`
	Version int               `json:"version"`
	Can     []string          `json:"can,omitempty"`
	Rules   map[string]string `json:"rules,omitempty"`
}

// Joined is how an app stands with the Hub.
type Joined struct {
	HasHub  bool   `json:"has_hub"`
	Member  bool   `json:"member"`
	Pending bool   `json:"pending"`
	ReqID   string `json:"req_id,omitempty"`
}

// Rule is one rule to set: free, ask or never, for a door, and for one agent
// when Who names it.
type Rule struct {
	Door string `json:"door"`
	Who  string `json:"who,omitempty"`
	Rule string `json:"rule"`
}

// Card is what an agent shows of itself while it runs.
type Card struct {
	// WHO
	ID        string `json:"id"`                   // e.g. "zperson:18420" or "lab:9012"
	PID       int    `json:"pid,omitempty"`        // OS PID on its host
	Name      string `json:"name,omitempty"`       // friendly name (e.g. "axon", "video-factory")
	Machine   string `json:"machine,omitempty"`    // host/node name
	Surface   string `json:"surface,omitempty"`    // "tui", "vscode", "acp", "headless"
	SessionID string `json:"session_id,omitempty"` // active session ID

	// WHAT
	Project       string    `json:"project,omitempty"`         // workspace/repo basename
	Cwd           string    `json:"cwd,omitempty"`             // full workspace directory
	Role          string    `json:"role,omitempty"`            // specialty/capability description
	Model         string    `json:"model,omitempty"`           // active LLM model
	State         string    `json:"state,omitempty"`           // starting, working, needs_you, idle, done, failed, unknown
	Busy          bool      `json:"busy,omitempty"`            // true while a turn is active
	CurrentStep   string    `json:"current_step,omitempty"`    // what it is doing right now
	StepStartedAt time.Time `json:"step_started_at,omitempty"` // when CurrentStep began
	CurrentTool   string    `json:"current_tool,omitempty"`    // active tool name, if any
	QuestionID    string    `json:"question_id,omitempty"`     // pending permission question ID
	Question      string    `json:"question,omitempty"`        // short scrubbed permission question
	Reason        string    `json:"reason,omitempty"`          // one-line reason when failed/unknown
	TraceID       string    `json:"trace_id,omitempty"`        // active trace ID

	// HOW
	Turn             int       `json:"turn,omitempty"`
	Requests         int       `json:"requests,omitempty"`
	PromptTokens     int       `json:"prompt_tokens,omitempty"`
	CompletionTokens int       `json:"completion_tokens,omitempty"`
	CostUSD          float64   `json:"cost_usd,omitempty"`
	StartedAt        time.Time `json:"started_at,omitempty"`
	UpdatedAt        time.Time `json:"updated_at,omitempty"`

	// WHY
	Topic         string `json:"topic,omitempty"`           // session title / goal
	LastUserInput string `json:"last_user_input,omitempty"` // latest user prompt/goal
	LastSummary   string `json:"last_summary,omitempty"`    // concise outcome of last turn
	PendingGate   string `json:"pending_gate,omitempty"`    // non-empty when waiting for approval/decision
}

// Machines lists the machines this one knows, itself first.
func (h *Home) Machines(ctx context.Context) ([]Machine, error) {
	var out []Machine
	err := h.call(ctx, http.MethodGet, "", MachinesPath, nil, &out)
	if len(out) > 0 && out[0].Addr == "" {
		out[0].Addr = h.addr()
	}
	return out, err
}

// Agents lists the agents that run on a machine, empty for this one.
func (h *Home) Agents(ctx context.Context, machine string) ([]Card, error) {
	out := []Card{}
	err := h.call(ctx, http.MethodGet, machine, AgentsPath, nil, &out)
	slices.SortFunc(out, func(a, b Card) int { return strings.Compare(a.ID, b.ID) })
	return out, err
}

// Questions lists what waits for a person on a machine.
func (h *Home) Questions(ctx context.Context, machine string) ([]Event, error) {
	out := []Event{}
	err := h.call(ctx, http.MethodGet, machine, QuestionsPath, nil, &out)
	return out, err
}

// Answer settles a question.
func (h *Home) Answer(ctx context.Context, machine string, a Answer) error {
	return h.call(ctx, http.MethodPost, machine, AnswerPath, a, nil)
}

// Rules are what a machine allows.
func (h *Home) Rules(ctx context.Context, machine string) (Member, error) {
	var out Member
	err := h.call(ctx, http.MethodGet, machine, RulesPath, nil, &out)
	return out, err
}

// SetRule changes one rule of a machine and returns them all.
func (h *Home) SetRule(ctx context.Context, machine string, r Rule) (Member, error) {
	var out Member
	err := h.call(ctx, http.MethodPost, machine, RulesPath, r, &out)
	return out, err
}

// Joined says whether there is a Hub and whether it knows this app.
func (h *Home) Joined(ctx context.Context) (Joined, error) {
	var out Joined
	err := h.call(ctx, http.MethodGet, "", JoinPath, nil, &out)
	return out, err
}

// Join asks the Hub to let this app in. Somebody it trusts has to say yes.
func (h *Home) Join(ctx context.Context) (Joined, error) {
	var out Joined
	err := h.call(ctx, http.MethodPost, "", JoinPath, nil, &out)
	return out, err
}

// Fleet starts, steers and stops agents on the named machine, empty for this one.
func (h *Home) Fleet(machine string) *FleetClient {
	return &FleetClient{BaseURL: h.URL, HTTP: h.HTTP, Machine: machine}
}

// Events follows a machine's questions and updates until ctx ends, and goes on
// where it was when the line breaks.
func (h *Home) Events(ctx context.Context, machine string, each func(Event)) error {
	var last uint64
	for ctx.Err() == nil {
		if req, err := h.request(ctx, http.MethodGet, machine, EventsPath+"?after="+strconv.FormatUint(last, 10), nil); err == nil {
			if resp, err := h.HTTP.Do(req); err == nil {
				if resp.StatusCode == http.StatusOK {
					sc := bufio.NewScanner(resp.Body)
					sc.Buffer(make([]byte, 4096), 1<<20)
					for sc.Scan() {
						data, ok := strings.CutPrefix(sc.Text(), "data: ")
						var ev Event
						if ok && json.Unmarshal([]byte(data), &ev) == nil && ev.Seq > last {
							last = ev.Seq
							each(ev)
						}
					}
				}
				resp.Body.Close()
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
	return ctx.Err()
}

// Status is what a program says it is doing right now.
type Status struct {
	AgentID       string    `json:"agent_id"`
	Machine       string    `json:"machine"`
	AgentName     string    `json:"agent_name"`
	App           string    `json:"app"`
	State         string    `json:"state"` // working, needs_you, idle, done, failed
	Step          string    `json:"step,omitempty"`
	StepStartedAt time.Time `json:"step_started_at,omitzero"`
	Reason        string    `json:"reason,omitempty"`
	At            time.Time `json:"at"`
	PID           int       `json:"pid,omitempty"`
}

// Report shows everybody what this program is doing.
func (h *Home) Report(ctx context.Context, s Status) error {
	req, err := h.request(ctx, http.MethodPost, "", StatePath, s)
	if err != nil {
		return err
	}
	resp, err := h.line.Do(req)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

// LineAsk is where and how an agent runs, or the PID of one that already does.
type LineAsk struct {
	Agent string   `json:"agent,omitempty"` // "" is Coder
	PID   int      `json:"pid,omitempty"`
	Dir   string   `json:"dir"`
	Args  []string `json:"args,omitempty"`
	Env   []string `json:"env,omitempty"`
}

// Line is a line to an agent on this machine, which then speaks ACP.
func (h *Home) Line(ctx context.Context, ask LineAsk) (io.ReadWriteCloser, error) {
	req, err := h.request(ctx, http.MethodPost, "", LinePath, ask)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", LineProtocol)
	resp, err := h.line.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoDaemon, err)
	}
	if resp.StatusCode == http.StatusSwitchingProtocols {
		if rw, ok := resp.Body.(io.ReadWriteCloser); ok {
			return rw, nil
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errors.New("the axon daemon here is an older release; it restarts by itself once its agents are done")
	}
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	return nil, fmt.Errorf("the axon daemon said: %s", strings.TrimSpace(string(said)))
}

func (h *Home) addr() string {
	u, err := url.Parse(h.URL)
	if err != nil {
		return ""
	}
	return u.Host
}

func (h *Home) request(ctx context.Context, method, machine, path string, in any) (*http.Request, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, h.URL+path, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if machine != "" && machine != h.addr() {
		req.Header.Set(MachineHeader, machine)
	}
	return req, nil
}

func (h *Home) call(ctx context.Context, method, machine, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, callWithin)
	defer cancel()
	req, err := h.request(ctx, method, machine, path, in)
	if err != nil {
		return err
	}
	resp, err := h.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 300 {
		return &Refused{Code: resp.StatusCode, Said: strings.TrimSpace(string(raw))}
	}
	if err != nil || out == nil || len(bytes.TrimSpace(raw)) == 0 {
		return err
	}
	return json.Unmarshal(raw, out)
}

// PermissionOf reads what an event's question asks, and its possible answers.
func PermissionOf(ev Event) (Permission, acp.Question) {
	var q acp.Question
	var p Permission
	_ = json.Unmarshal(ev.Params, &q)
	_ = json.Unmarshal(q.ToolCall.RawInput, &p)
	if p.Who == "" {
		p.Who = ev.Agent
	}
	if p.What == "" {
		p.What = q.ToolCall.Title
	}
	if len(q.Options) == 0 {
		q.Options = []acp.Answer{
			{ID: "allow_once", Name: "Once", Kind: "allow_once"},
			{ID: "allow_always", Name: "Always", Kind: "allow_always"},
			{ID: "reject_once", Name: "No", Kind: "reject_once"},
		}
	}
	return p, q
}
