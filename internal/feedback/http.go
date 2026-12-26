package feedback

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/atakang7/axon/v2/internal/control"
)

// ServeHTTP is how plugins outside this process take part:
//
//	POST /v1/feedback        Words in, Receipt out. 409 is a question for the user.
//	GET  /v1/feedback/news   News as it happens (SSE); ?after=ID catches up.
//	GET  /v1/feedback/trust  how often "done" was true.
//	POST /v1/feedback/ask    {"text": ...}: anything the user wants. {"answer": ...} back.
//	                         With a "key" it may be sent again after a cut, and is
//	                         done once. {"key": ..., "got": true}: the user sees it.
//	POST /v1/feedback/claim  {"id": ID}: may I tell the user this? 204 or 409.
//	POST /v1/feedback/hold   the same, for news that takes a while to give, ended by
//	POST /v1/feedback/told   {"id": ID, "reached": bool}
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	switch req.Method + " " + req.URL.Path {
	case "POST /v1/feedback":
		var in Words
		if json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&in) != nil {
			http.Error(w, "invalid feedback JSON", http.StatusBadRequest)
			return
		}
		out, err := r.Say(req.Context(), in)
		var unclear *UnclearError
		var no *control.UndoError
		switch {
		case errors.As(err, &unclear), errors.As(err, &no):
			http.Error(w, err.Error(), http.StatusConflict)
		case errors.Is(err, errNoWords):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, control.ErrCardNotFound), errors.Is(err, control.ErrNotFound):
			http.Error(w, err.Error(), http.StatusNotFound)
		case err != nil:
			http.Error(w, err.Error(), http.StatusBadGateway)
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(out)
		}
	case "POST /v1/feedback/claim", "POST /v1/feedback/hold", "POST /v1/feedback/told":
		var in struct {
			ID      int64 `json:"id"`
			Reached bool  `json:"reached"`
		}
		if json.NewDecoder(req.Body).Decode(&in) != nil {
			http.Error(w, "invalid JSON", http.StatusBadRequest)
			return
		}
		claim := r.Claim
		switch req.URL.Path {
		case "/v1/feedback/hold":
			claim = r.Hold
		case "/v1/feedback/told":
			claim = func(id int64) bool { r.Let(id, in.Reached); return true }
		}
		if !claim(in.ID) {
			http.Error(w, "the user has this already", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "POST /v1/feedback/ask":
		var in struct {
			Text string `json:"text"`
			Key  string `json:"key"`
			Got  bool   `json:"got"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, req.Body, 1<<20)).Decode(&in) != nil || strings.TrimSpace(in.Text) == "" && !in.Got {
			http.Error(w, `expected {"text": "..."}`, http.StatusBadRequest)
			return
		}
		if r.Ask == nil {
			http.Error(w, "nobody can answer here", http.StatusNotImplemented)
			return
		}
		if in.Got {
			r.got(in.Key)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if in.Key == "" { // sent once: all there is to know is whether the line held
			in.Key = control.NewKey()
			defer func() {
				if req.Context().Err() == nil {
					r.got(in.Key)
				}
			}()
		}
		answer, err := r.ask(req.Context(), in.Key, in.Text)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"answer": answer})
	case "GET /v1/feedback/trust":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(r.Tally.Read())
	case "GET /v1/feedback/news":
		after, err := strconv.ParseInt(req.URL.Query().Get("after"), 10, 64)
		if err != nil {
			after = r.Latest()
		}
		flush, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		// Where this listener stands, so it can catch up after a cut.
		_, _ = fmt.Fprintf(w, "id: %d\n\n", after)
		flush.Flush()
		_ = r.Listen(req.Context(), after, func(n News) error {
			data, err := json.Marshal(n)
			if err != nil {
				return nil
			}
			after = max(after, n.ID) // an older reminder does not move the listener back
			_, err = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", after, data)
			flush.Flush()
			return err
		})
	default:
		if r.Held != nil && req.URL.Path == "/v1/feedback/held" {
			r.Held.ServeHTTP(w, req)
			return
		}
		http.NotFound(w, req)
	}
}
