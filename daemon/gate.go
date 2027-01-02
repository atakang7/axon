package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/internal/atomicfile"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/policy"
)

// What an app may do here, one word each in its manifest's `can`. Running
// commands and touching files is never one of them: an app asks an agent.
const (
	canRead     = "read"
	canSend     = "send"
	canApprove  = "approve"
	canSettings = "settings"
	canExec     = "exec"
)

// What a machine's rules are about.
const (
	outside = "outside" // this machine itself: its files and its shell
	devices = "devices" // the agents on it

	downloads = "downloads" // programs fetched from the internet to run here
)

// answerWithin is how long a question waits for a person. No answer is a no.
const answerWithin = 2 * time.Minute

// gate is the one place where this machine decides who may do what on it.
type gate struct {
	mu     sync.Mutex
	rules  *hub.Manifest
	passes map[string]*policy.Pass
	asking map[string]*sync.Mutex // one question at a time per caller, door and job
}

type askingKey struct{}

// may decides whether the caller of r may do this here, asking a person when
// the rules say so, and answers r itself when it may not. Who is calling is
// what its key proved; nothing it says about itself counts.
func (d *Daemon) may(w http.ResponseWriter, r *http.Request, appCan, door, what string) bool {
	err := d.decide(telling(w, r), caller(r.Context()), strings.TrimSpace(r.Header.Get(home.JobHeader)), appCan, door, what)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
	}
	return err == nil
}

// telling keeps the caller of r told, instead of left guessing, while a person
// is being asked.
func telling(w http.ResponseWriter, r *http.Request) context.Context {
	return context.WithValue(r.Context(), askingKey{}, func(question string) {
		if question == "" {
			w.Header().Del(client.AskingHeader)
		} else {
			w.Header().Set(client.AskingHeader, question)
		}
		w.WriteHeader(http.StatusProcessing)
	})
}

func (d *Daemon) decide(ctx context.Context, who node.PeerIdentity, job, appCan, door, what string) error {
	if owner(who) {
		return nil
	}
	name := d.nameOf(who)
	if who.Kind == key.App {
		app, err := d.appManifest(who)
		if err == nil {
			err = policy.CheckAppAction(app, appCan)
		}
		if appCan != canRead || err != nil {
			rec := policy.DecisionRecord{At: time.Now().UTC(), Machine: d.Name, JobID: job, Who: name, Capability: appCan, Rule: policy.Free, Allowed: err == nil, Reason: "app manifest"}
			if err != nil {
				rec.Rule, rec.Reason = policy.Never, err.Error()
			}
			d.record(rec)
		}
		return err
	}
	if door == devices && (who.Kind == key.Machine || appCan == canRead) {
		return nil // a machine you let in carries its windows' messages; looking hurts nobody
	}
	return d.judge(ctx, who, job, door, what, "")
}

// judge follows this machine's rule for door, and asks a person where it says so.
// always is what their yes for good is written down for; door when empty.
func (d *Daemon) judge(ctx context.Context, who node.PeerIdentity, job, door, what, always string) error {
	name := d.nameOf(who)
	key := strings.Join([]string{name, door, job}, "\n")
	one := d.gate.one(key)
	one.Lock()
	defer one.Unlock()
	eng := &policy.Engine{
		Machine:     d.machineManifest(),
		MachinePub:  d.Keys.Self.Pub,
		MachinePriv: d.Keys.Self.Priv,
		OnDecision:  d.record,
		AskUser:     d.askPerson,
	}
	_, pass, err := eng.Evaluate(ctx, hub.Manifest{Kind: hub.Kind(who.Kind), Name: name}, policy.Request{
		Machine: d.Name, JobID: job, Actor: name, Capability: door, Action: what, Always: always, Pass: d.gate.pass(key),
	})
	if err != nil {
		return fmt.Errorf("%s did not let %s %s: %w", d.Name, name, what, err)
	}
	// Without a job there is nothing a second call could belong to.
	if pass != nil && job != "" {
		d.gate.keep(key, pass)
	}
	return nil
}

// MayDownload asks whether the agent called name may fetch and run pkg here.
func (d *Daemon) MayDownload(ctx context.Context, name, pkg string) error {
	who := node.PeerIdentity{Kind: key.Agent, Subject: name, Machine: d.Name}
	return d.decide(ctx, who, "", canExec, downloads, "download and run "+pkg)
}

// MayUse asks whether the agent called name may make call here, in this job.
func (d *Daemon) MayUse(ctx context.Context, name, job string, call policy.Call) error {
	return d.mayUse(ctx, node.PeerIdentity{Kind: key.Agent, Subject: name, Machine: d.Name}, job, call, false)
}

// mayUse looks the call up in the rule book. What no rule speaks of is as the
// machine's outside door says, unless the agent only looks around its project,
// or is ours: then you already chose its tools, in its axon.yaml.
func (d *Daemon) mayUse(ctx context.Context, who node.PeerIdentity, job string, call policy.Call, ours bool) error {
	name := d.nameOf(who)
	what := "use a tool"
	switch title := strings.TrimSpace(call.Title); {
	case title != "" && ours:
		what = "use " + title
	case title != "":
		what = title
	}
	rules := d.machineManifest().Rules
	rule, by := call.Judge(rules, name)
	if rule == policy.Free && rules[outside] == string(policy.Never) && !ours {
		rule = "" // the shut door says more
	}
	switch rule {
	case policy.Ask:
		return d.judge(ctx, who, job, by, what, call.Always())
	case policy.Free, policy.Never:
		d.record(policy.DecisionRecord{At: time.Now().UTC(), Machine: d.Name, JobID: job, Who: name, Capability: call.Kind, Rule: rule, Allowed: rule == policy.Free, Reason: by})
		if rule == policy.Never {
			return fmt.Errorf("%w: %s never allows %s here", policy.ErrDenied, d.Name, by)
		}
		return nil
	}
	if ours || call.Quiet() && rules[outside] != string(policy.Never) {
		return nil
	}
	return d.judge(ctx, who, job, outside, what, call.Always())
}

// handleMayUse is where this machine's own agents ask before each tool.
func (d *Daemon) handleMayUse(w http.ResponseWriter, r *http.Request) {
	who := caller(r.Context())
	if !who.Local {
		http.Error(w, "ask your own machine", http.StatusForbidden)
		return
	}
	var call policy.Call
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&call); err != nil || call.Kind == "" {
		http.Error(w, "need a tool call with its kind", http.StatusBadRequest)
		return
	}
	if err := d.mayUse(telling(w, r), who, strings.TrimSpace(r.Header.Get(home.JobHeader)), call, true); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// owner says the caller is you: this machine's own key, which only your own
// programs can open.
func owner(who node.PeerIdentity) bool { return who.Kind == key.Machine && who.Local }

// nameOf is the caller in plain words.
func (d *Daemon) nameOf(who node.PeerIdentity) string {
	if who.Kind == key.Machine {
		return who.Machine
	}
	return who.Subject + " on " + who.Machine
}

// appManifest is what an app may do: what the Hub signed when there is one,
// else what axon's own apps come with. An unknown app only reads.
func (d *Daemon) appManifest(who node.PeerIdentity) (hub.Manifest, error) {
	if d.HubDir != "" {
		h, err := hub.Open(d.HubDir, "hub")
		if err != nil {
			return hub.Manifest{}, err
		}
		m, ok := h.Get(string(hub.KindApp) + ":" + strings.ToLower(who.Subject))
		if !ok {
			return hub.Manifest{}, hub.ErrMemberNotFound
		}
		return m, nil
	}
	return policy.AppManifest(who.Subject), nil
}

// plain shows what a terminal would act on instead of print, so that a command
// cannot hide a part of itself from the person who is asked.
func plain(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == ' ' || unicode.IsGraphic(r) && !unicode.IsSpace(r) {
			b.WriteRune(r)
			continue
		}
		b.WriteString(strings.Trim(strconv.QuoteRune(r), "'"))
	}
	return b.String()
}

// askPerson puts the question in every window that may answer it, and says it
// aloud on this machine, so it is never lost when no such window is open.
func (d *Daemon) askPerson(ctx context.Context, q home.Permission) (hub.Manifest, policy.Answer, error) {
	ctx, cancel := context.WithTimeout(ctx, answerWithin)
	defer cancel()
	title := plain(fmt.Sprintf("%s wants to %s on %s", q.Who, q.What, q.Where))
	id := "q-" + strings.ToLower(rand.Text()[:8])
	log.Printf("asking you: %s (axon allow %s once|always|no)", title, id)
	if a, ok := d.Control.(interface{ Announce(string) }); ok {
		a.Announce(title + ". It waits for your yes.")
	}
	if tell, ok := ctx.Value(askingKey{}).(func(string)); ok {
		tell(id)
		defer tell("")
	}
	raw, _ := json.Marshal(q)
	picked, by, err := d.Relay.Ask(ctx, q.Who, "", id, acp.Question{
		ToolCall: acp.Update{ToolCallID: id, Title: title, RawInput: raw},
		Options: []acp.Answer{
			{ID: "allow_once", Name: "For this job", Kind: "allow_once"},
			{ID: "allow_always", Name: "Always", Kind: "allow_always"},
			{ID: "reject_once", Name: "No", Kind: "reject_once"},
		},
	})
	if err != nil {
		log.Printf("nobody answered %s, so it is a no", id)
		return hub.Manifest{}, policy.AnswerNo, err
	}
	yes := hub.Manifest{Kind: hub.KindApp, Name: by, Can: []string{canApprove}}
	switch picked {
	case "allow_once":
		return yes, policy.AnswerOnce, nil
	case "allow_always":
		return yes, policy.AnswerAlways, d.setRule(cmp.Or(q.Always, q.Capability), q.Who, policy.Free)
	}
	return yes, policy.AnswerNo, nil
}

// mayAnswer names the person's window behind r, or refuses it. An agent never
// answers, not even for another one.
func (d *Daemon) mayAnswer(r *http.Request) (string, error) {
	who := caller(r.Context())
	if owner(who) {
		return "you on " + d.Name, nil
	}
	if who.Kind != key.App {
		return "", policy.ErrCannotApprove
	}
	app, err := d.appManifest(who)
	if err != nil {
		return "", err
	}
	return d.nameOf(who), policy.CheckAppAction(app, canApprove)
}

// machineManifest is this machine's own signed rules. A file that is not
// signed by this machine counts for nothing. A Hub's door never opens.
func (d *Daemon) machineManifest() hub.Manifest {
	if d.IsHub {
		return policy.HubMachineManifest(d.Name)
	}
	d.gate.mu.Lock()
	defer d.gate.mu.Unlock()
	return d.rulesLocked()
}

func (d *Daemon) rulesFile() string {
	if d.StateDir == "" {
		return ""
	}
	return filepath.Join(d.StateDir, "machine-rules.json")
}

func (d *Daemon) rulesLocked() hub.Manifest {
	if d.gate.rules != nil {
		return *d.gate.rules
	}
	m := policy.MachineManifest(d.Name)
	if f := d.rulesFile(); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			var saved hub.Manifest
			if err = json.Unmarshal(b, &saved); err == nil {
				err = hub.Verify(d.Keys.Self.Pub, saved)
			}
			if err == nil {
				m = saved
			} else {
				log.Printf("%s is not signed by this machine; using the default rules: %v", f, err)
			}
		}
	}
	d.gate.rules = &m
	return m
}

// setRule writes the next signed version of this machine's rules. who is one
// caller in plain words, or empty for everyone.
func (d *Daemon) setRule(door, who string, rule policy.Rule) error {
	d.gate.mu.Lock()
	defer d.gate.mu.Unlock()
	old := d.rulesLocked()
	next := old
	next.Rules = map[string]string{}
	for k, v := range old.Rules {
		next.Rules[k] = v
	}
	next.Rules[policy.RuleKey(door, who)] = string(rule)
	next.Version++
	next.IssuedAt = time.Now().UTC()
	next, err := hub.Sign(d.Keys.Self.Priv, next)
	if err != nil {
		return err
	}
	if f := d.rulesFile(); f != "" {
		if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
			return err
		}
		b, _ := json.MarshalIndent(next, "", "  ")
		if err := atomicfile.Write(f, b, 0o600); err != nil {
			return err
		}
	}
	d.gate.rules = &next
	if rule != policy.Free {
		d.gate.passes = nil // what you take back is taken back now
	}
	return nil
}

// handleRules shows this machine's rules and changes one.
func (d *Daemon) handleRules(w http.ResponseWriter, r *http.Request) {
	who := caller(r.Context())
	if r.Method == http.MethodGet {
		if d.may(w, r, canRead, devices, "read its rules") {
			writeJSON(w, d.machineManifest())
		}
		return
	}
	if !owner(who) && who.Kind != key.App {
		http.Error(w, "only you change what this machine allows", http.StatusForbidden)
		return
	}
	if !d.may(w, r, canSettings, devices, "change its rules") {
		return
	}
	var in struct {
		Door string      `json:"door"`
		Who  string      `json:"who,omitempty"`
		Rule policy.Rule `json:"rule"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Door == "" ||
		(in.Rule != policy.Free && in.Rule != policy.Ask && in.Rule != policy.Never) {
		http.Error(w, `need {"door","rule"}, rule is free, ask or never`, http.StatusBadRequest)
		return
	}
	if d.IsHub {
		http.Error(w, "this is the Hub: its door stays shut", http.StatusForbidden)
		return
	}
	if err := d.setRule(in.Door, in.Who, in.Rule); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, d.machineManifest())
}

// record keeps every decision, so you can see later what was let in and by whom.
func (d *Daemon) record(rec policy.DecisionRecord) {
	path := d.PolicyTrace
	if path == "" && d.StateDir != "" {
		path = filepath.Join(d.StateDir, "decisions.jsonl")
	}
	if path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	b, _ := json.Marshal(rec)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		log.Printf("decision not recorded: %v", err)
		return
	}
	defer f.Close()
	_, _ = f.Write(append(b, '\n'))
}

func (g *gate) one(key string) *sync.Mutex {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.asking == nil || len(g.asking) > 1000 {
		g.asking = map[string]*sync.Mutex{}
	}
	if g.asking[key] == nil {
		g.asking[key] = &sync.Mutex{}
	}
	return g.asking[key]
}

func (g *gate) pass(key string) *policy.Pass {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.passes[key]
}

func (g *gate) keep(key string, p *policy.Pass) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := time.Now()
	for k, old := range g.passes {
		if now.After(old.ExpiresAt) {
			delete(g.passes, k)
		}
	}
	if g.passes == nil {
		g.passes = map[string]*policy.Pass{}
	}
	g.passes[key] = p
}
