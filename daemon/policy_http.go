package daemon

import (
	"encoding/json"
	"net/http"

	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/policy"
)

func (d *Daemon) handlePolicyCheck(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Actor          string   `json:"actor"`
		ActorKind      string   `json:"actor_kind"`
		ActorCan       []string `json:"actor_can"`
		AppAction      string   `json:"app_action"`
		Capability     string   `json:"capability"`
		Action         string   `json:"action"`
		JobID          string   `json:"job_id"`
		Chain          []string `json:"chain"`
		UntrustedInput bool     `json:"untrusted_input"`
		PrivateData    bool     `json:"private_data"`
		ExternalEffect bool     `json:"external_effect"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid policy check JSON", http.StatusBadRequest)
		return
	}
	if in.AppAction != "" {
		app := hub.Manifest{
			Kind: hub.Kind(in.ActorKind),
			Name: in.Actor,
			Can:  in.ActorCan,
		}
		if app.Kind == "" {
			app.Kind = hub.KindApp
		}
		if err := policy.CheckAppAction(app, in.AppAction); err != nil {
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, map[string]any{"allowed": false, "reason": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"allowed": true})
		return
	}

	machine := hub.Manifest{
		Kind: hub.KindMachine,
		Name: d.Name,
		Rules: map[string]string{
			"internet": "free",
			"devices":  "ask",
			"outside":  "ask",
		},
	}
	if d.IsHub {
		machine = policy.HubMachineManifest(d.Name)
	}
	eng := &policy.Engine{Machine: machine}
	actor := hub.Manifest{Kind: hub.KindAgent, Name: in.Actor}
	if in.ActorKind != "" {
		actor.Kind = hub.Kind(in.ActorKind)
	}
	rule, reason := eng.EffectiveRule(actor, policy.Request{
		Machine:        d.Name,
		JobID:          in.JobID,
		Actor:          in.Actor,
		Chain:          in.Chain,
		Capability:     in.Capability,
		Action:         in.Action,
		UntrustedInput: in.UntrustedInput,
		PrivateData:    in.PrivateData,
		ExternalEffect: in.ExternalEffect,
	})
	writeJSON(w, map[string]any{
		"rule":    string(rule),
		"allowed": rule == policy.Free,
		"reason":  reason,
	})
}
