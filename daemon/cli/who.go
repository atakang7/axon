package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"text/tabwriter"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/daemon/trust"
)

// RunWho prints the current state of every Axon agent across machines using
// the daemon's /v1/state endpoint (one query, <1s). If no local daemon is
// reachable and ClickHouse is configured, it runs the same single query directly.
func Who(store func() *state.ClickHouseStore) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	rows, err := fetchStateNow(ctx, store)
	if err != nil {
		return err
	}
	sort.Slice(rows, func(i, j int) bool {
		ai, aj := state.IsActive(rows[i].State), state.IsActive(rows[j].State)
		if ai != aj {
			return ai
		}
		if rows[i].State == state.NeedsYou && rows[j].State != state.NeedsYou {
			return true
		}
		if rows[j].State == state.NeedsYou && rows[i].State != state.NeedsYou {
			return false
		}
		return rows[i].At.After(rows[j].At)
	})

	active := 0
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "STATE\tAPP\tMACHINE\tAGENT\tSTEP\tUPDATED")
	for _, r := range rows {
		if state.IsActive(r.State) {
			active++
		}
		detail := r.Step
		if r.State == state.NeedsYou && r.Question != "" {
			detail = r.Question
		} else if (r.State == state.Failed || r.State == state.Unknown) && r.Reason != "" {
			detail = r.Reason
		}
		if detail == "" {
			detail = "-"
		}
		name := r.AgentName
		if name == "" {
			name = r.AgentID
		}
		ago := "-"
		if !r.At.IsZero() {
			ago = time.Since(r.At).Round(time.Second).String() + " ago"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n", r.State, r.App, r.Machine, name, detail, ago)
	}
	w.Flush()
	fmt.Printf("%d active\n", active)
	return nil
}

func fetchStateNow(ctx context.Context, store func() *state.ClickHouseStore) ([]state.Row, error) {
	// 1. Primary: query local daemon's /v1/state endpoint (windows never hold DB credentials).
	addr := home.Addr()
	if addr != "" {
		httpClient := client.As(key.App, "who").Client(2 * time.Second)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, trust.URL(addr)+"/v1/state", nil)
		if err == nil {
			if resp, err := httpClient.Do(req); err == nil {
				defer resp.Body.Close()
				if resp.StatusCode == http.StatusOK {
					var out struct {
						Agents []state.Row `json:"agents"`
					}
					if json.NewDecoder(resp.Body).Decode(&out) == nil {
						return out.Agents, nil
					}
				}
			}
		}
	}
	// 2. Fallback: the database itself, when no daemon is running.
	if st := store(); st != nil {
		return st.StateNow(ctx, time.Now().UTC(), state.DaemonStaleAfter)
	}
	return nil, errors.New("no local daemon or ClickHouse state store reachable")
}
