package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/node"
)

// Helper is pc-helper: the agent that does things on the machine itself.
type Helper interface {
	// Plan says a job in plain words, and whether it only looks.
	Plan(tool, args string) (what string, looks bool)
	Do(ctx context.Context, tool, args string) (result, receipt string)
}

// handlePCHelper passes a message to pc-helper. Whoever may send may ask it,
// but reaching outside is pc-helper's own doing, so the door asks about it, and
// the question names who it is for.
func (d *Daemon) handlePCHelper(w http.ResponseWriter, r *http.Request) {
	if d.Helper == nil {
		http.Error(w, "nobody uses a screen on this machine, so pc-helper is not here", http.StatusNotFound)
		return
	}
	var in struct {
		Tool string `json:"tool"`
		Args string `json:"args"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil || in.Tool == "" {
		http.Error(w, `need {"tool","args"}`, http.StatusBadRequest)
		return
	}
	who := caller(r.Context())
	if what, looks := d.Helper.Plan(in.Tool, in.Args); !looks && !owner(who) {
		helper := node.PeerIdentity{Kind: key.Agent, Subject: "pc-helper", Machine: d.Name, Local: true}
		job := strings.TrimSpace(r.Header.Get(client.JobHeader))
		if err := d.decide(r.Context(), helper, job, canExec, outside, what+", for "+d.nameOf(who)+","); err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
	}
	result, receipt := d.Helper.Do(r.Context(), in.Tool, in.Args)
	writeJSON(w, map[string]string{"result": result, "receipt": receipt})
}
