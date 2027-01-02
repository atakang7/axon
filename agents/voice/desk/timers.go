package desk

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RemoteTimers delegates Set, List, and Cancel to the local daemon's /v1/timers
// endpoint, falling back to Fallback only when the daemon cannot be reached.
type RemoteTimers struct {
	BaseURL  string
	HTTP     *http.Client
	Fallback TimerStore
}

func (rt *RemoteTimers) client() *http.Client {
	if rt.HTTP != nil {
		return rt.HTTP
	}
	return &http.Client{Timeout: 3 * time.Second}
}

func (rt *RemoteTimers) Set(duration time.Duration, label string) (ActiveTimer, error) {
	if duration <= 0 {
		return ActiveTimer{}, errors.New("duration must be positive")
	}
	body, _ := json.Marshal(map[string]any{
		"duration_ms": duration.Milliseconds(),
		"label":       label,
	})
	req, err := rt.newReq(http.MethodPost, "/v1/timers", bytes.NewReader(body))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		if resp, derr := rt.client().Do(req); derr == nil {
			defer resp.Body.Close()
			if resp.StatusCode >= 300 {
				msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
				return ActiveTimer{}, errors.New(strings.TrimSpace(string(msg)))
			}
			var out ActiveTimer
			if json.NewDecoder(resp.Body).Decode(&out) == nil {
				return out, nil
			}
		}
	}
	if rt.Fallback != nil {
		return rt.Fallback.Set(duration, label)
	}
	return ActiveTimer{}, errors.New("timer daemon unreachable")
}

func (rt *RemoteTimers) List() []ActiveTimer {
	req, err := rt.newReq(http.MethodGet, "/v1/timers", nil)
	if err == nil {
		if resp, derr := rt.client().Do(req); derr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var out []ActiveTimer
				if json.NewDecoder(resp.Body).Decode(&out) == nil {
					return out
				}
			}
		}
	}
	if rt.Fallback != nil {
		return rt.Fallback.List()
	}
	return nil
}

func (rt *RemoteTimers) Cancel(idOrAll string) int {
	req, err := rt.newReq(http.MethodDelete, "/v1/timers?target="+url.QueryEscape(idOrAll), nil)
	if err == nil {
		if resp, derr := rt.client().Do(req); derr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var out struct {
					Cancelled int `json:"cancelled"`
				}
				if json.NewDecoder(resp.Body).Decode(&out) == nil {
					return out.Cancelled
				}
			}
		}
	}
	if rt.Fallback != nil {
		return rt.Fallback.Cancel(idOrAll)
	}
	return 0
}

func (rt *RemoteTimers) newReq(method, path string, body io.Reader) (*http.Request, error) {
	base := strings.TrimRight(strings.TrimSpace(rt.BaseURL), "/")
	if base == "" {
		return nil, errors.New("empty BaseURL")
	}
	req, err := http.NewRequest(method, base+path, body)
	if err != nil {
		return nil, err
	}
	return req, nil
}
