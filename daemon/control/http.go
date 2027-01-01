package control

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// Handler exposes a ControlPlane over HTTP + SSE (/v1/agents/*, /v1/events).
func Handler(cp ControlPlane) http.Handler {
	mux := http.NewServeMux()
	handleAgents(mux, cp)
	handleCards(mux, cp)
	mux.HandleFunc("GET /v1/events", func(w http.ResponseWriter, r *http.Request) { streamEvents(w, r, cp) })
	return mux
}

func handleAgents(mux *http.ServeMux, cp ControlPlane) {
	mux.HandleFunc("GET /v1/agents", func(w http.ResponseWriter, r *http.Request) {
		list, err := cp.List(r.Context())
		writeList(w, list, err)
	})
	mux.HandleFunc("GET /v1/agents/{id}", func(w http.ResponseWriter, r *http.Request) {
		st, err := cp.Get(r.Context(), r.PathValue("id"))
		writeResult(w, st, err)
	})
	mux.HandleFunc("POST /v1/agents/spawn", withBody("spawn", func(r *http.Request, spec SpawnSpec) (AgentState, error) {
		return cp.Spawn(r.Context(), spec)
	}))
	mux.HandleFunc("POST /v1/agents/{id}/send", withBody("send", func(r *http.Request, req SendRequest) (SendResult, error) {
		return cp.Send(r.Context(), r.PathValue("id"), req)
	}))
	mux.HandleFunc("PATCH /v1/agents/{id}/config", withBody("config patch", func(r *http.Request, patch ConfigPatch) (AgentState, error) {
		return cp.Configure(r.Context(), r.PathValue("id"), patch)
	}))
	mux.HandleFunc("POST /v1/agents/{id}/interrupt", func(w http.ResponseWriter, r *http.Request) {
		writeDone(w, cp.Interrupt(r.Context(), r.PathValue("id")))
	})
	mux.HandleFunc("DELETE /v1/agents/{id}", func(w http.ResponseWriter, r *http.Request) {
		writeDone(w, cp.Stop(r.Context(), r.PathValue("id")))
	})
}

func handleCards(mux *http.ServeMux, cp ControlPlane) {
	mux.HandleFunc("GET /v1/cards", func(w http.ResponseWriter, r *http.Request) {
		cards, err := cp.ListCards(r.Context(), openOnly(r))
		writeList(w, cards, err)
	})
	mux.HandleFunc("POST /v1/cards", withBody("card", func(r *http.Request, card WorkCard) (WorkCard, error) {
		return cp.PublishCard(r.Context(), card)
	}))
	mux.HandleFunc("POST /v1/cards/{id}/reply", withBody("reply", func(r *http.Request, reply CardReply) (WorkCard, error) {
		return cp.ReplyCard(r.Context(), r.PathValue("id"), reply)
	}))
}

// streamEvents sends fleet events as SSE until the client leaves.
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
		data, err := json.Marshal(ev)
		if err != nil {
			continue
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}
}

func openOnly(r *http.Request) bool {
	open := r.URL.Query().Get("open")
	return open == "1" || open == "true"
}

// withBody decodes the JSON body, makes the call and writes its result.
func withBody[In, Out any](what string, call func(r *http.Request, in In) (Out, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var in In
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "invalid "+what+" JSON", http.StatusBadRequest)
			return
		}
		out, err := call(r, in)
		writeResult(w, out, err)
	}
}

func writeResult(w http.ResponseWriter, v any, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// writeList writes an empty list as [], never null.
func writeList[T any](w http.ResponseWriter, list []T, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []T{}
	}
	writeJSON(w, http.StatusOK, list)
}

func writeDone(w http.ResponseWriter, err error) {
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrCardNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrEmptyPrompt), errors.Is(err, ErrNoHeadline):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, ErrAlreadyEnded):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}
