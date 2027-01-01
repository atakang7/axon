// Package relay carries standard one-machine ACP messages between two daemons
// with idempotent delivery (nothing runs twice) and sequence-numbered event
// replay (nothing is lost across dropped lines).
package relay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// Envelope is one idempotent ACP call sent from one daemon to another.
type Envelope struct {
	MsgID       string          `json:"msg_id"`
	Target      string          `json:"target,omitempty"`
	Agent       string          `json:"agent"`
	Manifest    json.RawMessage `json:"manifest,omitempty"`
	Traceparent string          `json:"traceparent,omitempty"`
	Method      string          `json:"method"`
	Params      json.RawMessage `json:"params,omitempty"`
	// From is who asked the machine that passed this on. That machine fills it
	// in from the caller's key.
	From *From `json:"from,omitempty"`
}

// From is an app or an agent on the machine an Envelope comes from.
type From struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// Reply is the cached outcome of one Envelope.
type Reply struct {
	MsgID  string          `json:"msg_id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// Event is one sequenced outbound ACP update or permission question from the
// receiving daemon back to the calling window's daemon.
type Event struct {
	Seq         uint64          `json:"seq"`
	Agent       string          `json:"agent"`
	Traceparent string          `json:"traceparent,omitempty"`
	Method      string          `json:"method"` // acp.MethodUpdate or acp.MethodAsk
	QuestionID  string          `json:"question_id,omitempty"`
	Params      json.RawMessage `json:"params"`
}

// Answer delivers the user's answer to a pending permission QuestionID.
type Answer struct {
	QuestionID string `json:"question_id"`
	OptionID   string `json:"option_id"`
}

// AgentHandler handles one ACP call for an agent started from a signed manifest.
type AgentHandler func(ctx context.Context, m hub.Manifest, env Envelope) (any, error)

// Server receives relayed ACP envelopes on the target daemon, auto-starts
// agents from their signed manifests, deduplicates by MsgID, and replays
// sequenced events across reconnects.
type Server struct {
	Manifests      func(agentName string) (hub.Manifest, error)
	VerifyManifest func(agentName string, raw json.RawMessage) (hub.Manifest, error)
	Handle         AgentHandler
	// Caller names the app or agent behind r; nil when it is the machine itself.
	Caller func(r *http.Request) *From
	// MayForward refuses a caller this machine does not speak for elsewhere.
	MayForward func(r *http.Request) error
	// Sender names who sent an envelope, so that nobody reads the reply to
	// another's message by repeating its id.
	Sender func(r *http.Request, env Envelope) string
	// MayAnswer names who answers a question, or refuses them.
	MayAnswer func(r *http.Request) (string, error)
	// Road carries this machine's key to the next daemon.
	Road *http.Client

	// OnQuestion, when set, is notified when a permission question opens or is
	// answered/closed so the daemon can write needs_you / working state rows.
	OnQuestion func(agent, sessionID, questionID, question string, open bool)

	mu        sync.Mutex
	stateFile string
	started   map[string]hub.Manifest
	seen      map[string]Reply
	inFlight  map[string]chan struct{}
	seq       uint64
	events    []Event
	subs      map[uint64]chan Event
	subSeq    uint64
	questions map[string]chan picked
}

type picked struct{ option, by string }

// keepEvents and keepSeen bound what a daemon that runs for months remembers.
const (
	keepEvents = 2000
	keepSeen   = 5000

	// forwardWithin leaves the far machine time to ask its person.
	forwardWithin = 3 * time.Minute
)

// MethodAnswered tells every window that a question is settled.
const MethodAnswered = "_axon/answered"

// SetStateFile enables durable MsgID deduplication across daemon restarts.
func (s *Server) SetStateFile(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stateFile = path
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		var saved map[string]Reply
		if json.Unmarshal(data, &saved) == nil {
			for k, v := range saved {
				s.seen[k] = v
			}
		}
	}
}

func (s *Server) rememberLocked(id string, rep Reply) {
	if len(s.seen) >= keepSeen {
		// Any one goes: an envelope is only sent again within moments.
		for old := range s.seen {
			delete(s.seen, old)
			if len(s.seen) < keepSeen*9/10 {
				break
			}
		}
	}
	s.seen[id] = rep
}

func (s *Server) saveSeenLocked() {
	if s.stateFile == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(s.stateFile), 0o700)
	if b, err := json.Marshal(s.seen); err == nil {
		_ = atomicfile.Write(s.stateFile, b, 0o600)
	}
}

// NewServer constructs a relay Server.
func NewServer(manifests func(string) (hub.Manifest, error), handle AgentHandler) *Server {
	return &Server{
		Manifests: manifests,
		Handle:    handle,
		started:   map[string]hub.Manifest{},
		seen:      map[string]Reply{},
		inFlight:  map[string]chan struct{}{},
		subs:      map[uint64]chan Event{},
		questions: map[string]chan picked{},
	}
}

// Emit appends an outbound ACP update to the replay buffer and notifies live subscribers.
func (s *Server) Emit(agent, traceparent, method string, params any) Event {
	raw, _ := json.Marshal(params)
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.emitLocked(Event{Agent: agent, Traceparent: traceparent, Method: method, Params: raw})
}

func (s *Server) emitLocked(ev Event) Event {
	s.seq++
	ev.Seq = s.seq
	s.events = append(s.events, ev)
	if n := len(s.events); n > keepEvents {
		s.events = append([]Event(nil), s.events[n-keepEvents/2:]...)
	}
	for _, ch := range s.subs {
		select {
		case ch <- ev:
		default:
		}
	}
	return ev
}

// Ask puts a question to every window that listens and waits for the first
// answer, and returns it with who gave it. The question stays in the replay
// log, so a window that comes back later still sees it.
func (s *Server) Ask(ctx context.Context, agent, traceparent, questionID string, q acp.Question) (option, by string, err error) {
	raw, _ := json.Marshal(q)
	ch := make(chan picked, 1)
	s.mu.Lock()
	s.questions[questionID] = ch
	s.emitLocked(Event{Agent: agent, Traceparent: traceparent, Method: acp.MethodAsk, QuestionID: questionID, Params: raw})
	onQ := s.OnQuestion
	s.mu.Unlock()
	if onQ != nil {
		onQ(agent, q.SessionID, questionID, q.ToolCall.Title, true)
	}

	var got picked
	defer func() {
		params, _ := json.Marshal(map[string]string{"option_id": got.option, "by": got.by})
		s.mu.Lock()
		delete(s.questions, questionID)
		s.emitLocked(Event{Agent: agent, Traceparent: traceparent, Method: MethodAnswered, QuestionID: questionID, Params: params})
		onQDone := s.OnQuestion
		s.mu.Unlock()
		if onQDone != nil {
			onQDone(agent, q.SessionID, questionID, q.ToolCall.Title, false)
		}
	}()

	select {
	case got = <-ch:
		return got.option, got.by, nil
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
}

// Open lists the questions nobody answered yet.
func (s *Server) Open() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	open := []Event{}
	for _, ev := range s.events {
		if ev.Method == acp.MethodAsk && s.questions[ev.QuestionID] != nil {
			open = append(open, ev)
		}
	}
	return open
}

// Handler exposes the relay HTTP endpoints:
//   - POST /v1/relay/send
//   - GET  /v1/relay/events?after=<seq>
//   - GET  /v1/relay/questions
//   - POST /v1/relay/answer
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/relay/send", s.handleSend)
	mux.HandleFunc("GET /v1/relay/events", s.handleEvents)
	mux.HandleFunc("GET /v1/relay/questions", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, s.Open()) })
	mux.HandleFunc("POST /v1/relay/answer", s.handleAnswer)
	return mux
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	var env Envelope
	if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
		http.Error(w, "invalid envelope", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(env.MsgID) == "" {
		http.Error(w, "msg_id required", http.StatusBadRequest)
		return
	}

	// If targeting another daemon, forward the envelope with the same MsgID.
	if target := strings.TrimSpace(env.Target); target != "" {
		u, err := url.Parse(target)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
			http.Error(w, "invalid relay target URL", http.StatusBadRequest)
			return
		}
		if s.MayForward != nil {
			if err := s.MayForward(r); err != nil {
				http.Error(w, err.Error(), http.StatusForbidden)
				return
			}
		}
		fwd := env
		fwd.Target = ""
		if s.Caller != nil {
			if from := s.Caller(r); from != nil {
				fwd.From = from
			}
		}
		fwdCtx, cancel := context.WithTimeout(r.Context(), forwardWithin)
		defer cancel()
		cl := &Client{BaseURL: u.Scheme + "://" + u.Host, HTTP: s.Road}
		rep, err := cl.Send(fwdCtx, fwd)
		if err != nil {
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, Reply{MsgID: env.MsgID, Error: err.Error()})
			return
		}
		writeJSON(w, rep)
		return
	}

	// Verify signed manifest before executing anything (when configured).
	var verifiedManifest hub.Manifest
	var hasVerified bool
	if s.VerifyManifest != nil {
		vm, err := s.VerifyManifest(env.Agent, env.Manifest)
		if err != nil {
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, Reply{MsgID: env.MsgID, Error: err.Error()})
			return
		}
		verifiedManifest = vm
		hasVerified = true
	}

	// Idempotent deduplication: if already completed or in flight, wait/return cached reply.
	// Another sender's message is not this one, even under the same name.
	id := env.MsgID
	if s.Sender != nil {
		id = s.Sender(r, env) + " " + id
	}
	s.mu.Lock()
	if rep, ok := s.seen[id]; ok {
		s.mu.Unlock()
		writeJSON(w, rep)
		return
	}
	if waitCh, busy := s.inFlight[id]; busy {
		s.mu.Unlock()
		select {
		case <-waitCh:
			s.mu.Lock()
			rep := s.seen[id]
			s.mu.Unlock()
			writeJSON(w, rep)
		case <-r.Context().Done():
		}
		return
	}
	doneCh := make(chan struct{})
	s.inFlight[id] = doneCh
	m, alreadyStarted := s.started[env.Agent]
	s.mu.Unlock()

	var rep Reply
	rep.MsgID = env.MsgID

	if hasVerified {
		m = verifiedManifest
		s.mu.Lock()
		s.started[env.Agent] = m
		s.mu.Unlock()
	} else if !alreadyStarted {
		if s.Manifests == nil {
			rep.Error = "no manifest store configured"
		} else {
			loaded, err := s.Manifests(env.Agent)
			if err != nil {
				rep.Error = err.Error()
			} else {
				m = loaded
				s.mu.Lock()
				s.started[env.Agent] = m
				s.mu.Unlock()
			}
		}
	}

	if rep.Error == "" && s.Handle != nil {
		res, err := s.Handle(context.WithoutCancel(r.Context()), m, env)
		if err != nil {
			rep.Error = err.Error()
		} else if res != nil {
			rep.Result, _ = json.Marshal(res)
		}
	}

	s.mu.Lock()
	s.rememberLocked(id, rep)
	s.saveSeenLocked()
	delete(s.inFlight, id)
	close(doneCh)
	s.mu.Unlock()

	writeJSON(w, rep)
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	after, _ := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)

	s.mu.Lock()
	var backlog []Event
	for _, ev := range s.events {
		if ev.Seq > after {
			backlog = append(backlog, ev)
		}
	}
	s.subSeq++
	id := s.subSeq
	ch := make(chan Event, 64)
	s.subs[id] = ch
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		delete(s.subs, id)
		s.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	sent := after
	sendEv := func(ev Event) bool {
		if ev.Seq <= sent {
			return true
		}
		b, err := json.Marshal(ev)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		flusher.Flush()
		sent = ev.Seq
		return true
	}

	for _, ev := range backlog {
		if !sendEv(ev) {
			return
		}
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case ev := <-ch:
			if !sendEv(ev) {
				return
			}
		}
	}
}

func (s *Server) handleAnswer(w http.ResponseWriter, r *http.Request) {
	var a Answer
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		http.Error(w, "invalid answer", http.StatusBadRequest)
		return
	}
	by := ""
	if s.MayAnswer != nil {
		who, err := s.MayAnswer(r)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		by = who
	}
	s.mu.Lock()
	ch := s.questions[a.QuestionID]
	s.mu.Unlock()
	if ch == nil {
		http.Error(w, "nobody waits for this answer any more", http.StatusGone)
		return
	}
	select {
	case ch <- picked{a.OptionID, by}:
	default: // somebody was faster
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// Client sends idempotent ACP envelopes to a remote daemon's relay Server and
// automatically retries across dropped connections without duplicating work.
type Client struct {
	BaseURL    string
	HTTP       *http.Client
	RetryDelay time.Duration
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// Send delivers env to the remote daemon, retrying with the exact same MsgID
// on transient transport failures until it succeeds or ctx ends.
func (c *Client) Send(ctx context.Context, env Envelope) (Reply, error) {
	body, err := json.Marshal(env)
	if err != nil {
		return Reply{}, err
	}
	delay := c.RetryDelay
	if delay <= 0 {
		delay = 50 * time.Millisecond
	}
	url := strings.TrimRight(c.BaseURL, "/") + "/v1/relay/send"
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return Reply{}, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.httpClient().Do(req)
		if err == nil {
			var rep Reply
			derr := json.NewDecoder(resp.Body).Decode(&rep)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK && derr == nil {
				if rep.Error != "" {
					return rep, errors.New(rep.Error)
				}
				return rep, nil
			}
			if resp.StatusCode >= 400 && resp.StatusCode < 500 {
				return Reply{}, fmt.Errorf("relay send: %s", resp.Status)
			}
		}
		select {
		case <-ctx.Done():
			return Reply{}, ctx.Err()
		case <-time.After(delay):
		}
	}
}

// Answer sends the user's choice for questionID back to the remote daemon.
func (c *Client) Answer(ctx context.Context, a Answer) error {
	body, _ := json.Marshal(a)
	url := strings.TrimRight(c.BaseURL, "/") + "/v1/relay/answer"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("relay answer: %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

// Stream follows events starting after afterSeq, automatically reconnecting
// from the last received Seq if the network drops.
func (c *Client) Stream(ctx context.Context, afterSeq uint64, onEvent func(Event)) error {
	delay := c.RetryDelay
	if delay <= 0 {
		delay = 50 * time.Millisecond
	}
	last := afterSeq
	for ctx.Err() == nil {
		url := fmt.Sprintf("%s/v1/relay/events?after=%d", strings.TrimRight(c.BaseURL, "/"), last)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		streamClient := &http.Client{Transport: c.httpClient().Transport}
		resp, err := streamClient.Do(req)
		if err == nil && resp.StatusCode == http.StatusOK {
			sc := bufio.NewScanner(resp.Body)
			sc.Buffer(make([]byte, 4096), 1<<20)
			for sc.Scan() {
				line := sc.Text()
				if !strings.HasPrefix(line, "data: ") {
					continue
				}
				var ev Event
				if json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &ev) == nil {
					if ev.Seq > last {
						last = ev.Seq
						onEvent(ev)
					}
				}
			}
			resp.Body.Close()
		} else if resp != nil {
			resp.Body.Close()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
	return ctx.Err()
}
