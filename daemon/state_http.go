package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/daemon/state"
)

type stateNowResponse struct {
	At     time.Time   `json:"at"`
	Agents []state.Row `json:"agents"`
}

func (d *Daemon) handleStateNow(w http.ResponseWriter, r *http.Request) {
	if !d.may(w, r, canRead, devices, "read agent state") {
		return
	}
	now := time.Now().UTC()
	var rows []state.Row
	if d.StateStore != nil {
		if got, err := d.StateStore.StateNow(r.Context(), now, state.DaemonStaleAfter); err == nil {
			rows = got
		}
	}
	if rows == nil && d.StateWriter != nil {
		rows = d.StateWriter.LocalStateNow(now, state.DaemonStaleAfter)
	}
	if rows == nil {
		rows = []state.Row{}
	}
	writeJSON(w, stateNowResponse{At: now, Agents: rows})
}

func (d *Daemon) handleStateStream(w http.ResponseWriter, r *http.Request) {
	if !d.may(w, r, canRead, devices, "follow agent state") {
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	sinceStr := strings.TrimSpace(r.URL.Query().Get("since"))
	if sinceStr == "" {
		sinceStr = strings.TrimSpace(r.Header.Get("Last-Event-ID"))
	}
	var cursor time.Time
	if sinceStr != "" {
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05.000"} {
			if t, err := time.Parse(layout, sinceStr); err == nil {
				cursor = t.UTC()
				break
			}
		}
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	seen := map[string]struct{}{}
	emit := func(row state.Row) bool {
		if row.App == state.AppDaemon {
			return true
		}
		key := row.AgentID + ":" + strconv.FormatUint(row.Seq, 10)
		if _, dup := seen[key]; dup {
			return true
		}
		seen[key] = struct{}{}
		ts := row.RecordedAt
		if ts.IsZero() {
			ts = row.At
		}
		if ts.After(cursor) {
			cursor = ts
		}
		b, err := json.Marshal(row)
		if err != nil {
			return true
		}
		if _, err := fmt.Fprintf(w, "id: %s\ndata: %s\n\n", ts.UTC().Format(time.RFC3339Nano), b); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	// Subscribe BEFORE catch-up so no live transition is missed in the gap.
	var liveCh <-chan state.Row
	if d.StateWriter != nil {
		var unsub func()
		liveCh, unsub = d.StateWriter.Subscribe()
		defer unsub()
	}

	// Catch-up phase: send everything recorded after cursor.
	catchUp := func() bool {
		if d.StateStore != nil {
			if rows, err := d.StateStore.Since(r.Context(), cursor, 500); err == nil {
				for _, row := range rows {
					if !emit(row) {
						return false
					}
				}
				return true
			}
		}
		if d.StateWriter != nil {
			for _, row := range d.StateWriter.LocalSince(cursor) {
				if !emit(row) {
					return false
				}
			}
		}
		return true
	}
	if !catchUp() {
		return
	}

	var pollC <-chan time.Time
	if d.StateStore != nil {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		pollC = t.C
	}
	ping := time.NewTicker(15 * time.Second)
	defer ping.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case row := <-liveCh:
			if !emit(row) {
				return
			}
		case <-pollC:
			if !catchUp() {
				return
			}
		case <-ping.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
