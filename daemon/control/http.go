package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/acp"
)

// ACPPath is the single HTTP endpoint exposing a ControlPlane over ACP.
const ACPPath = "/v1/acp"

const (
	codeNotFound     = -32001
	codeCardNotFound = -32002
	codeAlreadyEnded = -32003
	codeEmptyPrompt  = -32004
	codeNoHeadline   = -32005
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *acp.Error      `json:"error,omitempty"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// Handler exposes a ControlPlane over ACP on a single endpoint (/v1/acp):
// POST handles JSON-RPC 2.0 ACP calls; GET streams ACP notifications as SSE.
func Handler(cp ControlPlane) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+ACPPath, func(w http.ResponseWriter, r *http.Request) {
		handleACP(w, r, cp)
	})
	mux.HandleFunc("GET "+ACPPath, func(w http.ResponseWriter, r *http.Request) {
		streamEvents(w, r, cp)
	})
	return mux
}

func handleACP(w http.ResponseWriter, r *http.Request, cp ControlPlane) {
	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeRPC(w, rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &acp.Error{Code: acp.CodeParse, Message: "invalid JSON: " + err.Error()},
		})
		return
	}
	params := req.Params
	if len(params) == 0 || string(params) == "null" {
		params = json.RawMessage("{}")
	}
	res, err := dispatchACP(r.Context(), cp, req.Method, params)
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	if err != nil {
		resp.Error = toACPError(err)
	} else if res == nil {
		resp.Result = struct{}{}
	} else {
		resp.Result = res
	}
	writeRPC(w, resp)
}

func dispatchACP(ctx context.Context, cp ControlPlane, method string, params json.RawMessage) (any, error) {
	switch method {
	case acp.MethodInitialize:
		return map[string]any{
			"protocolVersion": 1,
			"agentInfo":       acp.Info{Name: "axon-daemon", Title: "Axon Daemon"},
			"authMethods":     []any{},
			"agentCapabilities": map[string]any{
				"_meta":               map[string]any{"axon": struct{}{}},
				"sessionCapabilities": map[string]any{"list": struct{}{}, "close": struct{}{}},
			},
		}, nil

	case acp.MethodList:
		list, err := cp.List(ctx)
		if err != nil {
			return nil, err
		}
		if list == nil {
			list = []AgentState{}
		}
		sessions := make([]acp.Session, 0, len(list))
		for _, st := range list {
			sessions = append(sessions, acp.Session{
				ID:        st.ID,
				Cwd:       st.Cwd,
				Title:     st.Name,
				UpdatedAt: st.UpdatedAt.UTC().Format(time.RFC3339),
			})
		}
		meta, _ := json.Marshal(map[string]any{"axon": map[string]any{"agents": list}})
		return map[string]any{"sessions": sessions, "_meta": json.RawMessage(meta)}, nil

	case acp.MethodNew:
		var o acp.Open
		if err := json.Unmarshal(params, &o); err != nil {
			return nil, acp.Invalid(err)
		}
		var extra struct {
			Axon struct {
				Spec SpawnSpec `json:"spec"`
			} `json:"axon"`
		}
		if len(o.Meta) > 0 {
			if err := json.Unmarshal(o.Meta, &extra); err != nil {
				return nil, acp.Invalid(err)
			}
		}
		spec := extra.Axon.Spec
		if spec.Cwd == "" {
			spec.Cwd = o.Cwd
		}
		st, err := cp.Spawn(ctx, spec)
		if err != nil {
			return nil, err
		}
		meta, _ := json.Marshal(map[string]any{"axon": map[string]any{"agent": st}})
		return acp.Opened{SessionID: st.ID, Meta: meta}, nil

	case acp.MethodPrompt:
		var p acp.Prompt
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, acp.Invalid(err)
		}
		var extra struct {
			Axon struct {
				Mode SendMode `json:"mode"`
			} `json:"axon"`
		}
		if len(p.Meta) > 0 {
			_ = json.Unmarshal(p.Meta, &extra)
		}
		var parts []string
		for _, b := range p.Prompt {
			if b.Type == "text" || b.Type == "" {
				parts = append(parts, b.Text)
			}
		}
		res, err := cp.Send(ctx, p.SessionID, SendRequest{
			Prompt: strings.Join(parts, "\n"),
			Mode:   extra.Axon.Mode,
		})
		if err != nil {
			return nil, err
		}
		meta, _ := json.Marshal(map[string]any{"axon": map[string]any{"send": res}})
		return acp.Done{StopReason: acp.StopEndTurn, Meta: meta}, nil

	case acp.MethodCancel:
		var req struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, acp.Invalid(err)
		}
		return struct{}{}, cp.Interrupt(ctx, req.SessionID)

	case acp.MethodClose:
		var req struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, acp.Invalid(err)
		}
		return struct{}{}, cp.Stop(ctx, req.SessionID)

	case "_axon/get":
		var req struct {
			SessionID string `json:"sessionId"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, acp.Invalid(err)
		}
		return cp.Get(ctx, req.SessionID)

	case "_axon/configure":
		var req struct {
			SessionID string      `json:"sessionId"`
			Patch     ConfigPatch `json:"patch"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, acp.Invalid(err)
		}
		return cp.Configure(ctx, req.SessionID, req.Patch)

	case "_axon/cards/list":
		var req struct {
			Open bool `json:"open"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, acp.Invalid(err)
		}
		cards, err := cp.ListCards(ctx, req.Open)
		if err != nil {
			return nil, err
		}
		if cards == nil {
			cards = []WorkCard{}
		}
		return cards, nil

	case "_axon/cards/publish":
		var card WorkCard
		if err := json.Unmarshal(params, &card); err != nil {
			return nil, acp.Invalid(err)
		}
		return cp.PublishCard(ctx, card)

	case "_axon/cards/reply":
		var req struct {
			ID    string    `json:"id"`
			Reply CardReply `json:"reply"`
		}
		if err := json.Unmarshal(params, &req); err != nil {
			return nil, acp.Invalid(err)
		}
		return cp.ReplyCard(ctx, req.ID, req.Reply)
	}
	return nil, acp.NoMethod(method)
}

// streamEvents sends fleet events as ACP notifications over SSE until the client leaves.
func streamEvents(w http.ResponseWriter, r *http.Request, cp ControlPlane) {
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
		data, err := json.Marshal(rpcNotification{
			JSONRPC: "2.0",
			Method:  "_axon/event",
			Params:  ev,
		})
		if err != nil {
			continue
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}
}

func writeRPC(w http.ResponseWriter, resp rpcResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

func toACPError(err error) *acp.Error {
	var ae *acp.Error
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case errors.Is(err, ErrNotFound):
		return &acp.Error{Code: codeNotFound, Message: err.Error()}
	case errors.Is(err, ErrCardNotFound):
		return &acp.Error{Code: codeCardNotFound, Message: err.Error()}
	case errors.Is(err, ErrAlreadyEnded):
		return &acp.Error{Code: codeAlreadyEnded, Message: err.Error()}
	case errors.Is(err, ErrEmptyPrompt):
		return &acp.Error{Code: codeEmptyPrompt, Message: err.Error()}
	case errors.Is(err, ErrNoHeadline):
		return &acp.Error{Code: codeNoHeadline, Message: err.Error()}
	default:
		return &acp.Error{Code: acp.CodeInternal, Message: err.Error()}
	}
}

func fromACPError(ae *acp.Error) error {
	switch ae.Code {
	case codeNotFound:
		return fmt.Errorf("%w: %s", ErrNotFound, ae.Message)
	case codeCardNotFound:
		return fmt.Errorf("%w: %s", ErrCardNotFound, ae.Message)
	case codeAlreadyEnded:
		return fmt.Errorf("%w: %s", ErrAlreadyEnded, ae.Message)
	case codeEmptyPrompt:
		return fmt.Errorf("%w: %s", ErrEmptyPrompt, ae.Message)
	case codeNoHeadline:
		return fmt.Errorf("%w: %s", ErrNoHeadline, ae.Message)
	default:
		return ae
	}
}
