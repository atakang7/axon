package control

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// Job is one piece of work somebody did, and how it turned out. Nothing in the
// code says which worker is good at what: these are all Axon goes by.
type Job struct {
	Agent   string        `json:"agent"`
	Runner  string        `json:"runner"`
	Model   string        `json:"model,omitempty"` // "" is the runner's own default
	Project string        `json:"project,omitempty"`
	About   []string      `json:"about,omitempty"` // the words of the request, shortened
	Took    time.Duration `json:"took"`
	Cost    float64       `json:"cost,omitempty"`   // US dollars, 0 when nobody said
	Right   *bool         `json:"right,omitempty"`  // nil until something or somebody showed it
	Failed  string        `json:"failed,omitempty"` // why it could not go on at all
	Until   time.Time     `json:"until,omitzero"`   // when its limit ends, where it said so
	At      time.Time     `json:"at"`               // when it ended
}

// Standing is what one worker has shown so far.
type Standing struct {
	Runner  string        `json:"runner"`
	Jobs    int           `json:"jobs"`
	Right   int           `json:"right"`
	Wrong   int           `json:"wrong"`
	Failed  int           `json:"failed,omitempty"`
	Typical time.Duration `json:"typical_ns,omitempty"` // how long a job takes it
	Cost    float64       `json:"cost,omitempty"`       // what a job costs, where known
	Chance  float64       `json:"chance"`               // that its next job is right
	Resting *time.Time    `json:"resting_until,omitempty"`
	Why     string        `json:"resting_because,omitempty"`
}

// Costly is a WorkerHandle that knows what its last turn cost in US dollars.
type Costly interface{ LastCost() float64 }

const (
	keepJobs = 500
	// even is the least that is thought of somebody nothing is known about.
	even = 0.5
	// closeEnough is how near two chances of success must be to count as the same, so
	// that the faster or cheaper one is taken.
	closeEnough = 0.1
	// fades is how long until a job counts half as much.
	fades = 30 * 24 * time.Hour
	// Below doubtful, work is looked at by a second agent.
	doubtful = 0.6
	// A worker that could not go on is left alone this long, twice as long each
	// further time: a quota or a login comes back by itself or not at all.
	restFirst, restMost = 10 * time.Minute, 24 * time.Hour
)

// record keeps the jobs in a file.
type record struct {
	mu   sync.Mutex
	file string
	jobs []Job
}

// KeepRecord loads and keeps what every worker did in file.
func (m *Manager) KeepRecord(file string) {
	m.record.mu.Lock()
	defer m.record.mu.Unlock()
	m.record.file = file
	if b, err := os.ReadFile(file); err == nil {
		_ = json.Unmarshal(b, &m.record.jobs)
	}
}

// SetRunners tells who can work here, the usual one first.
func (m *Manager) SetRunners(who func() []string) {
	m.mu.Lock()
	m.runners = who
	m.mu.Unlock()
}

// SetNames tells which of them a user means by a name.
func (m *Manager) SetNames(named func(said string) string) {
	m.mu.Lock()
	m.named = named
	m.mu.Unlock()
}

func (m *Manager) candidates() []string {
	m.mu.RLock()
	who := m.runners
	m.mu.RUnlock()
	if who == nil {
		return nil
	}
	return who()
}

func (r *record) add(j Job) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.jobs = append(r.jobs, j)
	if n := len(r.jobs) - keepJobs; n > 0 {
		r.jobs = append([]Job(nil), r.jobs[n:]...)
	}
	r.saveLocked()
}

// judge says how the job behind a result turned out: the last one agent had
// ended by then. A later judgement counts more than an earlier one.
func (r *record) judge(agent string, by time.Time, right bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.jobs) - 1; i >= 0; i-- {
		j := &r.jobs[i]
		if j.Agent != agent || j.At.After(by) || j.Failed != "" {
			continue
		}
		if j.Right == nil || *j.Right != right {
			j.Right = &right
			r.saveLocked()
		}
		return
	}
}

func (r *record) saveLocked() {
	if r.file == "" {
		return
	}
	if b, err := json.Marshal(r.jobs); err == nil {
		_ = atomicfile.Save(r.file, b)
	}
}

// did notes one finished turn. A checker's own work is not judged by anybody,
// so only its failures say something.
func (m *Manager) did(st AgentState, h WorkerHandle, task string, took time.Duration, err error) {
	if st.For != "" && err == nil {
		return
	}
	j := Job{Agent: st.ID, Runner: st.Runner, Model: st.Model, Project: st.Project, About: about(task), Took: took, At: time.Now()}
	if err != nil {
		j.Failed, j.Until = clipText(err.Error(), 200), limitEnds(err.Error(), j.At)
	}
	if c, ok := h.(Costly); ok {
		j.Cost = c.LastCost()
	}
	m.record.add(j)
}

// about is what a request is about: its words, cut short so that endings do
// not matter in any language.
func about(text string) []string {
	var out []string
	seen := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		rs := []rune(w)
		if len(rs) < 3 {
			continue
		}
		if w = string(rs[:min(len(rs), 5)]); !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
		if len(out) == 60 {
			break
		}
	}
	return out
}

// guess is what the record says about giving some work to one worker.
type guess struct {
	runner string
	chance float64 // of getting it right
	seen   float64 // how much like it was judged before
	took   float64 // seconds, 0 when unknown
	cost   float64 // dollars, 0 when unknown
	resting
}

type resting struct {
	until time.Time
	why   string
}

// guesses looks at the jobs most like this one first: those that share its
// rarer words, and those in the same project.
func (r *record) guesses(who []string, project, prompt string, now time.Time) []guess {
	r.mu.Lock()
	jobs := append([]Job(nil), r.jobs...)
	r.mu.Unlock()

	in := map[string]float64{}
	for _, j := range jobs {
		for _, w := range j.About {
			in[w]++
		}
	}
	worth := func(w string) float64 { return math.Log(1 + float64(len(jobs)+1)/(in[w]+1)) }
	size := func(ws []string) (sum float64) {
		for _, w := range ws {
			sum += worth(w)
		}
		return sum
	}
	words := about(prompt)
	has := map[string]bool{}
	for _, w := range words {
		has[w] = true
	}
	mine := size(words)
	like := func(j Job) float64 {
		shared := 0.0
		for _, w := range j.About {
			if has[w] {
				shared += worth(w)
			}
		}
		l := 0.1 // it is work, at least
		if shared > 0 {
			l += 0.6 * shared / math.Sqrt(mine*size(j.About))
		}
		if project != "" && strings.EqualFold(project, j.Project) {
			l += 0.3
		}
		// Workers change: what one did long ago says less about it now.
		return l * math.Exp2(-now.Sub(j.At).Hours()/fades.Hours())
	}

	right, judged := 0.0, 0.0
	out := make([]guess, len(who))
	for i, name := range who {
		g := guess{runner: name}
		var good, tw, tsum, cw, csum float64
		for _, j := range jobs {
			if j.Runner != name || j.Model != "" || j.Failed != "" {
				continue
			}
			l := like(j)
			if j.Right != nil {
				judged++
				g.seen += l
				if *j.Right {
					right++
					good += l
				}
			}
			if s := j.Took.Seconds(); s > 0 {
				tw, tsum = tw+l, tsum+l*math.Log(s)
			}
			if j.Cost > 0 {
				cw, csum = cw+l, csum+l*math.Log(j.Cost)
			}
		}
		g.chance = good // finished below, once everybody was counted
		if tw > 0 {
			g.took = math.Exp(tsum / tw)
		}
		if cw > 0 {
			g.cost = math.Exp(csum / cw)
		}
		g.resting = rests(jobs, name, now)
		out[i] = g
	}
	// Somebody new is thought of like everybody else, and never as worse than even.
	usual := max(even, (right+1)/(judged+2))
	for i := range out {
		out[i].chance = (out[i].chance + usual) / (out[i].seen + 1)
	}
	return out
}

// rests says until when a worker is left alone, because the last things it was
// given all ended with it unable to go on.
func rests(jobs []Job, runner string, now time.Time) resting {
	n, last := 0, Job{}
	for i := len(jobs) - 1; i >= 0; i-- {
		if jobs[i].Runner != runner {
			continue
		}
		if jobs[i].Failed == "" {
			break
		}
		if n++; n == 1 {
			last = jobs[i]
		}
	}
	if n == 0 {
		return resting{}
	}
	d := restMost
	if n < 9 {
		d = min(restFirst<<(n-1), restMost)
	}
	until := last.At.Add(d)
	if !last.Until.IsZero() {
		until = last.Until
	}
	if until.After(now) {
		return resting{until, last.Failed}
	}
	return resting{}
}

// choose picks who gets some work: whoever is likeliest to get it right, and
// among those as good as each other the quicker and cheaper one.
func choose(all []guess, want string) (guess, string) {
	var fit []guess
	for _, g := range all {
		if g.until.IsZero() {
			fit = append(fit, g)
		}
	}
	if len(fit) == 0 {
		fit = all // nobody is well: better to try than to refuse
	}
	best := 0.0
	for _, g := range fit {
		best = max(best, g.chance)
	}
	typical := func(of func(guess) float64) float64 {
		sum, n := 0.0, 0.0
		for _, g := range fit {
			if v := of(g); v > 0 {
				sum, n = sum+math.Log(v), n+1
			}
		}
		return math.Exp(sum / max(n, 1))
	}
	took := func(g guess) float64 { return g.took }
	cost := func(g guess) float64 { return g.cost }
	price := func(g guess) float64 {
		t, c := 1.0, 1.0
		if g.took > 0 {
			t = g.took / typical(took)
		}
		if g.cost > 0 {
			c = g.cost / typical(cost)
		}
		switch want {
		case "fast":
			return t
		case "cheap":
			return c
		}
		return t * c
	}
	var pick guess
	better := false
	for _, g := range fit {
		if best-g.chance > closeEnough {
			continue
		}
		// A small difference is no reason to leave the usual one.
		if pick.runner == "" || price(g) < 0.75*price(pick) {
			better, pick = pick.runner != "", g
		}
	}
	switch {
	case pick.seen == 0 && !better && pick.runner == all[0].runner:
		return pick, "the usual one; nothing on record says otherwise"
	case better:
		return pick, "as good as the others at this, and quicker or cheaper"
	case pick.seen == 0:
		return pick, "the others did badly at this or cannot work now, so it gets a try"
	}
	return pick, fmt.Sprintf("likeliest to get this right, going by its past work (%.0f%%)", 100*pick.chance)
}

// assign picks a worker for a spec that names none. It leaves alone what the
// user chose: a runner, a model that belongs to one, or a session to go on with.
func (m *Manager) assign(spec SpawnSpec, not map[string]bool) (SpawnSpec, bool) {
	if NormalizeModel(spec.Runner) != "" || NormalizeModel(spec.Model) != "" || spec.SessionID != "" {
		return spec, false
	}
	var who []string
	for _, name := range m.candidates() {
		if !not[name] {
			who = append(who, name)
		}
	}
	if len(who) == 0 {
		return spec, false
	}
	all := m.record.guesses(who, projectOf(spec), spec.InitialPrompt, time.Now())
	if len(not) > 0 { // somebody already failed at this: do not wake the resting
		var up []guess
		for _, g := range all {
			if g.until.IsZero() {
				up = append(up, g)
			}
		}
		if all = up; len(all) == 0 {
			return spec, false
		}
	}
	if spec.Not != "" {
		if others := slices.DeleteFunc(slices.Clone(all), func(g guess) bool { return g.runner == spec.Not || !g.until.IsZero() }); len(others) > 0 {
			all = others
		}
	}
	pick, why := choose(all, strings.ToLower(strings.TrimSpace(spec.Want)))
	spec.Runner, spec.Why = pick.runner, why

	seen := 0.0
	for _, g := range all {
		seen += g.seen
	}
	m.mu.RLock()
	canCheck := m.checked != nil
	m.mu.RUnlock()
	if canCheck && spec.Check == nil && spec.For == "" && len(not) == 0 &&
		strings.TrimSpace(spec.InitialPrompt) != "" && seen >= 1 && pick.chance < doubtful {
		spec.Check = &Check{}
		spec.Why += "; work like this went wrong before, so it is checked"
	}
	return spec, true
}

// Record is what each worker here has shown, going by work like about ("" for
// any).
func (m *Manager) Record(_ context.Context, about string) ([]Standing, error) {
	who := m.candidates()
	m.record.mu.Lock()
	jobs := append([]Job(nil), m.record.jobs...)
	m.record.mu.Unlock()
	known := map[string]int{}
	for i, name := range who {
		known[name] = i
	}
	for _, j := range jobs {
		if _, ok := known[j.Runner]; !ok {
			known[j.Runner] = len(who)
			who = append(who, j.Runner)
		}
	}
	out := make([]Standing, len(who))
	for i, g := range m.record.guesses(who, "", about, time.Now()) {
		out[i] = Standing{Runner: g.runner, Chance: math.Round(100*g.chance) / 100, Cost: g.cost, Why: g.why,
			Typical: time.Duration(g.took * float64(time.Second)).Round(time.Second)}
		if !g.until.IsZero() {
			out[i].Resting = &g.until
		}
	}
	for _, j := range jobs {
		s := &out[known[j.Runner]]
		s.Jobs++
		switch {
		case j.Failed != "":
			s.Failed++
		case j.Right != nil && *j.Right:
			s.Right++
		case j.Right != nil:
			s.Wrong++
		}
	}
	return out, nil
}

// handOver gives an agent's work to another worker after its own could not go
// on. The agent stays the same to everybody else. It says no when the user
// chose the worker, or when nobody is left.
func (m *Manager) handOver(w *managedWorker, failed queuedPrompt, cause error) bool {
	w.mu.Lock()
	st, old := w.state, w.handle
	w.mu.Unlock()
	if st.Why == "" || st.Model != "" {
		return false
	}
	began, maker := "began this and could not go on: %s]\nLook at what is already changed in this folder, then finish it:\n%s", ""
	if st.For != "" {
		began = "was to check this and could not: %s]\n%s"
		if b, err := m.resolve(st.For); err == nil {
			b.mu.Lock()
			maker = b.state.Runner
			b.mu.Unlock()
		}
	}
	not := map[string]bool{st.Runner: true}
	for _, name := range failed.tried {
		not[name] = true
	}
	for {
		spec, ok := m.assign(SpawnSpec{Name: st.Name, Cwd: st.Cwd, Project: st.Project, Role: st.Role, Mode: st.Mode, Machine: st.Machine,
			NoReasoning: st.NoReasoning, ContextLimit: st.ContextLimit, InitialPrompt: failed.task(), For: st.For, Not: maker}, not)
		if !ok {
			return false
		}
		not[spec.Runner] = true
		session := fmt.Sprintf("worker-%d-%d", time.Now().UnixNano(), m.seq.Add(1))
		handle, err := m.factory(w.ctx, spec.Normalize(), session)
		if err != nil {
			m.record.add(Job{Agent: st.ID, Runner: spec.Runner, Failed: clipText(err.Error(), 200), At: time.Now()})
			continue
		}
		next := queuedPrompt{prompt: failed.prompt, continues: true, about: failed.task(), round: failed.round, look: failed.look, tried: keys(not)}
		if !failed.handed {
			next.handed = true
			next.prompt = fmt.Sprintf("[Another agent "+began,
				clipText(cause.Error(), 200), failed.prompt)
			if st.LastSummary != "" {
				next.prompt += "\n\nWhat was done before that: " + st.LastSummary
			}
		}
		w.mu.Lock()
		if w.stopped || w.ctx.Err() != nil {
			w.mu.Unlock()
			_ = handle.Close()
			return true
		}
		w.handle, w.known = handle, ""
		w.state.Runner, w.state.Why, w.state.SessionID, w.state.PID = spec.Runner, spec.Why, session, handle.PID()
		w.state.CurrentStep = "handing over to " + spec.Runner
		w.queue = append([]queuedPrompt{next}, w.queue...)
		w.mu.Unlock()
		_ = old.Close()
		m.persist()
		m.emit(FleetEvent{Kind: EventConfigured, AgentID: st.ID,
			Summary: fmt.Sprintf("%s could not go on (%s), so %s carries on", st.Runner, clipText(cause.Error(), 120), spec.Runner)})
		return true
	}
}

// whoElse is the worker that could take over from one that failed, though the
// user did not leave the choice to Axon. "" is nobody.
func (m *Manager) whoElse(st AgentState, failed queuedPrompt) string {
	not := map[string]bool{st.Runner: true}
	for _, name := range failed.tried {
		not[name] = true
	}
	spec, _ := m.assign(SpawnSpec{Name: st.Name, Cwd: st.Cwd, Project: st.Project, InitialPrompt: failed.task()}, not)
	return spec.Runner
}

// WayOn is the question to the user after an agent failed.
func (st AgentState) WayOn() string {
	if st.Instead == "" && !st.GoesOn.IsZero() {
		return "" // it does so by itself
	}
	if st.Instead == "" {
		return "Shall I try again?"
	}
	verb := "carry on"
	if st.For != "" {
		verb = "check it"
	}
	return fmt.Sprintf("Shall %s %s instead?", called(st.Instead), verb)
}

// useOther gives a failed agent the worker the user was offered, for its next
// prompt. It changes nothing when none was offered.
func (m *Manager) useOther(ctx context.Context, w *managedWorker) error {
	w.mu.Lock()
	st, old := w.state, w.handle
	w.mu.Unlock()
	if st.Status != StatusError || st.Instead == "" || st.LimitOver() {
		return nil
	}
	session := fmt.Sprintf("worker-%d-%d", time.Now().UnixNano(), m.seq.Add(1))
	var next WorkerHandle
	if old != nil { // else it is opened when it is needed
		var err error
		next, err = m.factory(ctx, SpawnSpec{Name: st.Name, Runner: st.Instead, Machine: st.Machine, SessionID: session, Cwd: st.Cwd, Project: st.Project,
			Role: st.Role, Mode: st.Mode, NoReasoning: st.NoReasoning, ContextLimit: st.ContextLimit}.Normalize(), session)
		if err != nil {
			return fmt.Errorf("%s could not start: %w", st.Instead, err)
		}
	}
	w.mu.Lock()
	if w.stopped || w.state.SessionID != st.SessionID || (w.handle == nil) != (old == nil) || w.state.Status != StatusError { // a second yes was quicker
		w.mu.Unlock()
		if next != nil {
			_ = next.Close()
		}
		return nil
	}
	w.handle, w.known = next, ""
	w.state.Runner, w.state.Model, w.state.Instead = st.Instead, "", ""
	w.state.Why, w.state.SessionID = "the user agreed to it", session
	if next != nil {
		w.state.PID = next.PID()
	}
	w.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	m.persist()
	return nil
}

func keys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}
