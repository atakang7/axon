package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/policy"
)

func (d *Daemon) resolveAuthoritativeApp(actor string, kind hub.Kind, claimedCan []string) (hub.Manifest, error) {
	if kind == "" {
		kind = hub.KindApp
	}
	// If a Hub is configured, NEVER trust caller-claimed capabilities; look up
	// the member's real signed manifest from the Hub.
	if d.HubDir != "" {
		h, err := hub.Open(d.HubDir, "hub")
		if err != nil {
			return hub.Manifest{}, err
		}
		key := string(kind) + ":" + strings.ToLower(strings.TrimSpace(actor))
		m, ok := h.Get(key)
		if !ok {
			return hub.Manifest{}, hub.ErrMemberNotFound
		}
		return m, nil
	}
	// Defense in depth even without a Hub dir: Voice can never exec/approve/settings.
	if strings.EqualFold(strings.TrimSpace(actor), "voice") {
		return hub.Manifest{Kind: kind, Name: actor, Can: []string{"read", "send"}}, nil
	}
	return hub.Manifest{Kind: kind, Name: actor, Can: claimedCan}, nil
}

func (d *Daemon) machinePolicyManifest() hub.Manifest {
	if d.IsHub {
		return policy.HubMachineManifest(d.Name)
	}
	return hub.Manifest{
		Kind: hub.KindMachine,
		Name: d.Name,
		Rules: map[string]string{
			"internet": "free",
			"devices":  "ask",
			"outside":  "ask",
		},
	}
}

func (d *Daemon) recordPolicyTrace(rec policy.DecisionRecord) {
	path := d.PolicyTrace
	if path == "" {
		path = os.Getenv("AXON_POLICY_TRACE")
	}
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	b, err := json.Marshal(rec)
	if err != nil {
		return
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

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
		app, err := d.resolveAuthoritativeApp(in.Actor, hub.Kind(in.ActorKind), in.ActorCan)
		if err != nil {
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, map[string]any{"allowed": false, "reason": err.Error()})
			return
		}
		if err := policy.CheckAppAction(app, in.AppAction); err != nil {
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, map[string]any{"allowed": false, "reason": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"allowed": true})
		return
	}

	eng := &policy.Engine{Machine: d.machinePolicyManifest()}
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

func (d *Daemon) handlePolicyExecute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		QuestionID     string   `json:"question_id"`
		Actor          string   `json:"actor"`
		ActorKind      string   `json:"actor_kind"`
		Capability     string   `json:"capability"`
		Action         string   `json:"action"`
		Command        string   `json:"command"`
		JobID          string   `json:"job_id"`
		Chain          []string `json:"chain"`
		UntrustedInput bool     `json:"untrusted_input"`
		PrivateData    bool     `json:"private_data"`
		ExternalEffect bool     `json:"external_effect"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid policy execute JSON", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(in.Command) == "" {
		http.Error(w, "command is required", http.StatusBadRequest)
		return
	}
	isApp := strings.EqualFold(in.ActorKind, string(hub.KindApp)) || strings.EqualFold(strings.TrimSpace(in.Actor), "voice")
	if !isApp && d.HubDir != "" && strings.TrimSpace(in.Actor) != "" {
		if h, err := hub.Open(d.HubDir, "hub"); err == nil {
			if _, ok := h.Get(string(hub.KindApp) + ":" + strings.ToLower(strings.TrimSpace(in.Actor))); ok {
				isApp = true
			}
		}
	}
	if isApp {
		app, err := d.resolveAuthoritativeApp(in.Actor, hub.KindApp, nil)
		if err != nil || policy.CheckAppAction(app, "exec") != nil {
			d.recordPolicyTrace(policy.DecisionRecord{
				At:         time.Now().UTC(),
				Machine:    d.Name,
				JobID:      in.JobID,
				Who:        in.Actor,
				Capability: in.Capability,
				Rule:       policy.Never,
				Allowed:    false,
				Reason:     "app lacks exec capability",
			})
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, map[string]any{"allowed": false, "reason": "app lacks exec capability"})
			return
		}
	}

	eng := &policy.Engine{Machine: d.machinePolicyManifest()}
	actor := hub.Manifest{Kind: hub.KindAgent, Name: in.Actor}
	if in.ActorKind != "" {
		actor.Kind = hub.Kind(in.ActorKind)
	}
	req := policy.Request{
		Machine:        d.Name,
		JobID:          in.JobID,
		Actor:          in.Actor,
		Chain:          in.Chain,
		Capability:     in.Capability,
		Action:         in.Action,
		UntrustedInput: in.UntrustedInput,
		PrivateData:    in.PrivateData,
		ExternalEffect: in.ExternalEffect,
	}
	rule, reason := eng.EffectiveRule(actor, req)

	switch rule {
	case policy.Never:
		d.recordPolicyTrace(policy.DecisionRecord{
			At:         time.Now().UTC(),
			Machine:    d.Name,
			JobID:      in.JobID,
			Who:        in.Actor,
			Capability: in.Capability,
			Rule:       rule,
			Allowed:    false,
			Reason:     reason,
		})
		w.WriteHeader(http.StatusForbidden)
		writeJSON(w, map[string]any{"allowed": false, "rule": string(rule), "reason": reason})
		return

	case policy.Ask:
		qid := strings.TrimSpace(in.QuestionID)
		if qid == "" {
			qid = fmt.Sprintf("q-%d", time.Now().UnixNano())
		}
		ans, err := d.Relay.Ask(r.Context(), in.Actor, "", qid, acp.Question{
			Options: []acp.Answer{
				{ID: "allow_once", Name: "Allow once", Kind: "allow_once"},
				{ID: "allow_always", Name: "Allow always", Kind: "allow_always"},
				{ID: "reject_once", Name: "Reject", Kind: "reject_once"},
			},
		})
		allowed := err == nil && (ans == "allow_once" || ans == "allow_always")
		d.recordPolicyTrace(policy.DecisionRecord{
			At:         time.Now().UTC(),
			Machine:    d.Name,
			JobID:      in.JobID,
			Who:        in.Actor,
			Capability: in.Capability,
			Rule:       rule,
			Allowed:    allowed,
			Reason:     reason,
		})
		if !allowed {
			w.WriteHeader(http.StatusForbidden)
			writeJSON(w, map[string]any{"allowed": false, "rule": string(rule), "answer": ans})
			return
		}

	default:
		d.recordPolicyTrace(policy.DecisionRecord{
			At:         time.Now().UTC(),
			Machine:    d.Name,
			JobID:      in.JobID,
			Who:        in.Actor,
			Capability: in.Capability,
			Rule:       rule,
			Allowed:    true,
			Reason:     reason,
		})
	}

	out, code, err := d.runShell(r.Context(), in.Command)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"allowed": true,
		"rule":    string(rule),
		"output":  out,
		"exit":    code,
	})
}
