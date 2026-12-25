package control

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
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/netx"
)

// Handler exposes a ControlPlane over HTTP + SSE (/v1/agents/*, /v1/events).
func Handler(cp ControlPlane) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/agents", func(w http.ResponseWriter, r *http.Request) {
		list, err := cp.List(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if list == nil {
			list = []AgentState{}
		}
		writeJSON(w, http.StatusOK, list)
	})
	mux.HandleFunc("GET /v1/agents/{id}", func(w http.ResponseWriter, r *http.Request) {
		st, err := cp.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /v1/agents/spawn", func(w http.ResponseWriter, r *http.Request) {
		var spec SpawnSpec
		if err := json.NewDecoder(r.Body).Decode(&spec); err != nil {
			http.Error(w, "invalid spawn JSON", http.StatusBadRequest)
			return
		}
		st, err := cp.Spawn(r.Context(), spec)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("POST /v1/agents/{id}/send", func(w http.ResponseWriter, r *http.Request) {
		var req SendRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid send JSON", http.StatusBadRequest)
			return
		}
		res, err := cp.Send(r.Context(), r.PathValue("id"), req)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
	})
	mux.HandleFunc("POST /v1/agents/{id}/interrupt", func(w http.ResponseWriter, r *http.Request) {
		if err := cp.Interrupt(r.Context(), r.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("PATCH /v1/agents/{id}/config", func(w http.ResponseWriter, r *http.Request) {
		var patch ConfigPatch
		if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
			http.Error(w, "invalid config patch JSON", http.StatusBadRequest)
			return
		}
		st, err := cp.Configure(r.Context(), r.PathValue("id"), patch)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("DELETE /v1/agents/{id}", func(w http.ResponseWriter, r *http.Request) {
		if err := cp.Stop(r.Context(), r.PathValue("id")); err != nil {
			writeErr(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /v1/record", func(w http.ResponseWriter, r *http.Request) {
		rec, ok := cp.(interface {
			Record(context.Context, string) ([]Standing, error)
		})
		if !ok {
			http.NotFound(w, r)
			return
		}
		out, err := rec.Record(r.Context(), r.URL.Query().Get("about"))
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /v1/cards", func(w http.ResponseWriter, r *http.Request) {
		openOnly := r.URL.Query().Get("open") == "1" || r.URL.Query().Get("open") == "true"
		cards, err := cp.ListCards(r.Context(), openOnly)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if cards == nil {
			cards = []WorkCard{}
		}
		writeJSON(w, http.StatusOK, cards)
	})
	mux.HandleFunc("POST /v1/cards", func(w http.ResponseWriter, r *http.Request) {
		var card WorkCard
		if err := json.NewDecoder(r.Body).Decode(&card); err != nil {
			http.Error(w, "invalid card JSON", http.StatusBadRequest)
			return
		}
		if card.VerifyStatus == "pass" && card.CycleID == "" {
			card.VerifyStatus = "unverified" // nobody passes their own work
		}
		out, err := cp.PublishCard(r.Context(), card)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("POST /v1/cards/{id}/reply", func(w http.ResponseWriter, r *http.Request) {
		var reply CardReply
		if err := json.NewDecoder(r.Body).Decode(&reply); err != nil {
			http.Error(w, "invalid reply JSON", http.StatusBadRequest)
			return
		}
		out, err := cp.ReplyCard(r.Context(), r.PathValue("id"), reply)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("GET /v1/artifact", func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimSpace(r.URL.Query().Get("path"))
		if p == "" {
			http.Error(w, "need path", http.StatusBadRequest)
			return
		}
		// A page an agent wrote must not be able to use this API.
		w.Header().Set("Content-Security-Policy", "sandbox")
		http.ServeFile(w, r, p)
	})
	mux.HandleFunc("GET /board", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, boardHTML)
	})
	if mgr, ok := cp.(*Manager); ok {
		mux.HandleFunc("GET /v1/timeline", func(w http.ResponseWriter, r *http.Request) {
			agentID := r.URL.Query().Get("agent_id")
			evs := mgr.Timeline(agentID, 120)
			if evs == nil {
				evs = []FleetEvent{}
			}
			writeJSON(w, http.StatusOK, evs)
		})
		mux.HandleFunc("GET /v1/focus", func(w http.ResponseWriter, r *http.Request) {
			card, ok := mgr.FocusedCard()
			writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "card": card})
		})
		mux.HandleFunc("POST /v1/focus", func(w http.ResponseWriter, r *http.Request) {
			var in struct {
				CardID  string `json:"card_id"`
				Machine string `json:"machine"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
				http.Error(w, "invalid focus JSON", http.StatusBadRequest)
				return
			}
			if in.CardID == "" || in.Machine == "" || strings.EqualFold(in.Machine, mgr.Machine()) {
				mgr.SetFocusedCard(in.CardID)
			} else if err := mgr.FocusPeerCard(r.Context(), in.Machine, in.CardID); err != nil {
				writeErr(w, err)
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "card_id": in.CardID})
		})
		mux.HandleFunc("GET /v1/peers", func(w http.ResponseWriter, r *http.Request) {
			writeJSON(w, http.StatusOK, mgr.Peers(r.Context()))
		})
		mux.HandleFunc("GET /v1/mesh/overview", func(w http.ResponseWriter, r *http.Request) {
			openOnly := r.URL.Query().Get("open") == "1" || r.URL.Query().Get("open") == "true"
			writeJSON(w, http.StatusOK, mgr.MeshOverview(r.Context(), openOnly))
		})
		mux.HandleFunc("/v1/peer/{machine}/{rest...}", mgr.servePeerAPI)
		mux.HandleFunc("/v1/proxy/{machine}/{port}/{rest...}", func(w http.ResponseWriter, r *http.Request) {
			mgr.ServeRemotePortProxy(w, r, r.PathValue("machine"), r.PathValue("port"), r.PathValue("rest"))
		})
	}
	mux.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		ch, err := cp.Subscribe(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
		for ev := range ch {
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	})
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

const busyHeader = "X-Axon-Busy"

func writeErr(w http.ResponseWriter, err error) {
	var no *UndoError
	switch {
	case errors.As(err, &no):
		if busy := (*BusyError)(nil); errors.As(err, &busy) {
			w.Header().Set(busyHeader, "1") // an older Axon reads the words alone
		}
		http.Error(w, no.Text, http.StatusUnprocessableEntity)
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrCardNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrEmptyPrompt), errors.Is(err, ErrNoHeadline), errors.Is(err, ErrNoTimer):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrAlreadyEnded):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

// HTTPClient implements ControlPlane over HTTP/SSE against any local or
// Tailscale axon-node daemon.
type HTTPClient struct {
	BaseURL string
	Token   string
	HTTP    *http.Client

	machine string // another machine, reached through that daemon; see On
}

func (c *HTTPClient) url(path string) string {
	if c.machine != "" {
		path = on(c.machine, strings.TrimPrefix(path, "/v1/"))
	}
	return strings.TrimRight(c.BaseURL, "/") + path
}

func (c *HTTPClient) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return netx.NewClient(netx.Options{Transport: netx.Machines, Timeout: 10 * time.Second})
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
	req, err := http.NewRequestWithContext(ctx, method, c.url(path), body)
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
		if resp.StatusCode == http.StatusBadGateway {
			return fmt.Errorf("%w: %s", errAway, strings.TrimSpace(string(msg)))
		}
		if resp.StatusCode == http.StatusUnprocessableEntity {
			no := UndoError{strings.TrimSpace(string(msg))}
			if resp.Header.Get(busyHeader) != "" {
				return &BusyError{no}
			}
			return &no
		}
		if _, where, no := strings.Cut(string(msg), ErrNoFolder.Error()); no {
			return fmt.Errorf("%w%s", ErrNoFolder, strings.TrimSpace(where))
		}
		return fmt.Errorf("control %s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	if out != nil && resp.StatusCode != http.StatusNoContent {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

// once posts what is done once however often it is said, thanks to its key. So
// it is said again when this computer's daemon was started anew while it
// listened. Another machine may be off for long: whoever asks decides there.
func (c *HTTPClient) once(ctx context.Context, key, path string, in, out any) error {
	err := c.do(ctx, http.MethodPost, path, in, out)
	if key != "" && c.machine == "" && Unanswered(err) && !errors.Is(err, errAway) && ctx.Err() == nil {
		err = c.do(ctx, http.MethodPost, path, in, out)
	}
	return err
}

// errAway is the word of a daemon that could not pass a request on.
var errAway = errors.New("not reached")

// Unanswered is whether a request ended without an answer: the machine is away,
// or went while it answered.
func Unanswered(err error) bool {
	var u *url.Error
	return errors.As(err, &u) || errors.Is(err, errAway) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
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
	err := c.once(ctx, spec.Key, "/v1/agents/spawn", spec, &out)
	return out, err
}

func (c *HTTPClient) Send(ctx context.Context, agentID string, req SendRequest) (SendResult, error) {
	var out SendResult
	err := c.once(ctx, req.Key, "/v1/agents/"+url.PathEscape(agentID)+"/send", req, &out)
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

// Record is what each worker there has shown at work like about.
func (c *HTTPClient) Record(ctx context.Context, about string) ([]Standing, error) {
	var out []Standing
	err := c.do(ctx, http.MethodGet, "/v1/record?about="+url.QueryEscape(about), nil, &out)
	return out, err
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

// Overview is every agent and card on every machine the daemon can reach.
func (c *HTTPClient) Overview(ctx context.Context, openOnly bool) (MeshOverview, error) {
	path := "/v1/mesh/overview"
	if openOnly {
		path += "?open=1"
	}
	var out MeshOverview
	err := c.do(ctx, http.MethodGet, path, nil, &out)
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

// streamStarts is how long a machine may take to begin its stream of events.
var streamStarts = 10 * time.Second

func (c *HTTPClient) Subscribe(ctx context.Context) (<-chan FleetEvent, error) {
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url("/v1/events"), nil)
	if err != nil {
		cancel()
		return nil, err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	streamClient := netx.NewClient(netx.Options{Transport: c.client().Transport})
	// An old connection to a computer that went dark swallows the request.
	quiet := time.AfterFunc(streamStarts, cancel)
	resp, err := streamClient.Do(req)
	if !quiet.Stop() && err == nil {
		resp.Body.Close()
		err = context.DeadlineExceeded
	}
	if err != nil {
		cancel()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		cancel()
		resp.Body.Close()
		return nil, fmt.Errorf("control SSE: %s", resp.Status)
	}
	ch := make(chan FleetEvent, 64)
	go func() {
		defer close(ch)
		defer cancel()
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
