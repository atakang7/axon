package timers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ServeHTTP lets other programs on this computer share its timers:
//
//	GET    /v1/timers             the running ones
//	POST   /v1/timers             {"seconds": 600, "label": "tea"}
//	DELETE /v1/timers?which=tea   by name or ID, or "all"
func (s *Store) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var out any
	var err error
	switch r.Method {
	case http.MethodGet:
		out, err = s.List(r.Context())
	case http.MethodPost:
		var in struct {
			Seconds int64  `json:"seconds"`
			Label   string `json:"label"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in) != nil {
			http.Error(w, "invalid timer JSON", http.StatusBadRequest)
			return
		}
		if in.Seconds <= 0 || in.Seconds > int64(longest/time.Second) {
			http.Error(w, "a timer needs a time between one second and one year", http.StatusBadRequest)
			return
		}
		out, err = s.Set(r.Context(), time.Duration(in.Seconds)*time.Second, in.Label)
	case http.MethodDelete:
		which := r.URL.Query().Get("which")
		if strings.TrimSpace(which) == "" {
			http.Error(w, `say which timer, or "all"`, http.StatusBadRequest)
			return
		}
		var n int
		n, err = s.Cancel(r.Context(), which)
		out = map[string]int{"cancelled": n}
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

// Client is the Store as seen from another program.
type Client struct {
	BaseURL string // the daemon, such as http://127.0.0.1:19336
}

func (c Client) Set(ctx context.Context, d time.Duration, label string) (Timer, error) {
	var t Timer
	// Rounded up: a timer may be a moment late, never early.
	seconds := int64((d + time.Second - 1) / time.Second)
	err := c.do(ctx, http.MethodPost, "", map[string]any{"seconds": seconds, "label": label}, &t)
	return t, err
}

func (c Client) List(ctx context.Context) ([]Timer, error) {
	var out []Timer
	err := c.do(ctx, http.MethodGet, "", nil, &out)
	return out, err
}

func (c Client) Cancel(ctx context.Context, which string) (int, error) {
	if strings.TrimSpace(which) == "" {
		which = "all"
	}
	var out struct{ Cancelled int }
	err := c.do(ctx, http.MethodDelete, "?which="+url.QueryEscape(which), nil, &out)
	return out.Cancelled, err
}

func (c Client) do(ctx context.Context, method, query string, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+"/v1/timers"+query, body)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return errors.New("timers need Axon running in the background on this computer, and it is not")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return errors.New(strings.TrimSpace(string(msg)))
	}
	return json.NewDecoder(res.Body).Decode(out)
}
