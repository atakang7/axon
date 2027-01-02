// Package desk is what Voice has at hand while she talks: web lookup, timers the
// daemon keeps, and the road to pc-helper. Nothing in here touches the PC itself.
package desk

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	helperPath = "/v1/pc-helper"
	jobHeader  = "X-Axon-Job"

	// sameJob is how long a pause still belongs to the same job, so one yes
	// covers "open it, full screen, a bit louder".
	sameJob = 2 * time.Minute
	// helperLimit leaves you time to say yes.
	helperLimit = 150 * time.Second
)

// waitingAfter is how long Voice stays silent before she looks whether the PC
// is waiting for you.
var waitingAfter = 1500 * time.Millisecond

// RemoteHelper sends jobs to pc-helper through the daemon's door.
type RemoteHelper struct {
	BaseURL string
	HTTP    *http.Client
	// Later gets the receipt of a job that had to wait for your yes.
	Later func(receipt string)

	mu   sync.Mutex
	job  string
	last time.Time
}

func (h *RemoteHelper) jobID() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.job == "" || time.Since(h.last) > sameJob {
		h.job = rand.Text()
	}
	h.last = time.Now()
	return h.job
}

// Do runs one job. When the PC is asking you first it says so right away, and
// the job goes on by itself once you answer.
func (h *RemoteHelper) Do(ctx context.Context, tool, args string) (string, string, error) {
	type answer struct {
		out, receipt string
		err          error
	}
	done := make(chan answer, 1)
	jctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), helperLimit)
	go func() {
		out, receipt, err := h.send(jctx, tool, args)
		done <- answer{out, receipt, err}
	}()
	tick := time.NewTicker(waitingAfter)
	defer tick.Stop()
	for {
		select {
		case a := <-done:
			cancel()
			return a.out, a.receipt, a.err
		case <-ctx.Done():
			cancel()
			return "", "", ctx.Err()
		case <-tick.C:
			if !h.waiting(ctx) {
				continue
			}
			go func() {
				defer cancel()
				a := <-done
				if h.Later == nil {
					return
				}
				if a.err != nil {
					a.receipt = "not done: " + a.err.Error()
				}
				h.Later(a.receipt)
			}()
			return `{"waiting_for_yes":true,"note":"Not done yet. The PC is asking the user for a yes first, in Axon Mobile or with axon allow. Say that in a few words. It happens by itself after the yes."}`, tool + " waits for your yes", nil
		}
	}
}

func (h *RemoteHelper) send(ctx context.Context, tool, args string) (string, string, error) {
	body, _ := json.Marshal(map[string]string{"tool": tool, "args": args})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.BaseURL+helperPath, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set(jobHeader, h.jobID())
	resp, err := h.client().Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", errors.New(strings.TrimSpace(string(raw)))
	}
	var out struct{ Result, Receipt string }
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", "", err
	}
	return out.Result, out.Receipt, nil
}

// waiting says pc-helper has a question open.
func (h *RemoteHelper) waiting(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, h.BaseURL+"/v1/relay/questions", nil)
	if err != nil {
		return false
	}
	resp, err := h.client().Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode == http.StatusOK && bytes.Contains(raw, []byte("pc-helper on "))
}

func (h *RemoteHelper) client() *http.Client {
	if h.HTTP != nil {
		return h.HTTP
	}
	return http.DefaultClient
}
