package axon

// Memory v2: records say what they are about and when they apply, so context
// assembly can load them without the model asking; they are written with
// care. See ORCHESTRATOR.md (rule 3).
//
//   - Nothing that quotes injected context is stored (memory must not learn
//     from itself).
//   - Paraphrases merge into one record that keeps all of its support.
//   - What the user said is active at once. What a model inferred (a rule,
//     taste or lesson from the brother, a judge or a worker) stays a
//     candidate until two distinct episodes support it.
//   - kind "name" records what the user calls something ("stan" →
//     project:standard-ui): the one part of grounding the world index cannot
//     derive.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// paraphraseCos is the cosine (text-embedding-3-small, 512 dims) at and above
// which two records of the same kind and scope say the same thing. Measured
// on the real store: paraphrases scored 0.78-0.90, related but distinct
// lessons 0.65-0.75.
const paraphraseCos = 0.77

// clusterFloor bounds a merged cluster: every member must be at least this
// close to every other, so merges do not chain across themes.
const clusterFloor = 0.70

// quotesInjected reports text that contains a block axon injected into a
// prompt (<AXON_MEMORY>, <context>, ...) rather than anyone's own words.
func quotesInjected(s string) bool {
	if strings.Contains(s, "<AXON_MEMORY>") || strings.Contains(s, "</AXON_MEMORY>") {
		return true
	}
	for _, m := range injectedBlock.FindAllStringSubmatch(s, -1) {
		if m[1] == m[2] && strings.ToUpper(m[1]) == m[1] {
			return true
		}
	}
	return false
}

// scopeFromAbout derives the scope: the first project a record is about, or
// global.
func scopeFromAbout(about []string) string {
	for _, a := range about {
		if strings.HasPrefix(a, "project:") {
			return a
		}
	}
	return "global"
}

// inferred reports a record that a model concluded rather than the user or a
// test stating it.
func inferred(r MemoryRecord) bool {
	if r.Source == "user" || r.Source == "test" {
		return false
	}
	return r.Kind == "rule" || r.Kind == "taste" || r.Kind == "lesson" || r.Kind == "name" || r.Kind == "decision"
}

// gateStatus is active, or candidate for an inference that fewer than two
// episodes support.
func gateStatus(r MemoryRecord) string {
	if inferred(r) && len(r.Episodes) < 2 {
		return "candidate"
	}
	return "active"
}

func embedText(r MemoryRecord) string {
	s := r.Kind + " " + r.Key + ": " + r.Text
	if r.AppliesWhen != "" {
		s += " (applies when " + r.AppliesWhen + ")"
	}
	if len(r.Forms) > 0 {
		s += " [called " + strings.Join(r.Forms, ", ") + "]"
	}
	return s
}

// mergeRecords folds n into old: one record, the union of their support, the
// stronger source's wording.
func mergeRecords(old, n MemoryRecord) MemoryRecord {
	m := old
	if sourceWeight[n.Source] > sourceWeight[m.Source] {
		m.Text, m.Source, m.Vector = n.Text, n.Source, n.Vector
		if n.Key != "" {
			m.Key = n.Key
		}
		if n.Quote != "" {
			m.Quote = n.Quote
		}
	}
	for _, e := range strings.Split(n.Evidence, "; ") {
		if e != "" && !strings.Contains(m.Evidence, e) {
			m.Evidence = strings.TrimPrefix(m.Evidence+"; "+e, "; ")
		}
	}
	if n.Confidence > m.Confidence {
		m.Confidence = n.Confidence
	}
	m.About = union(m.About, n.About)
	m.Forms = union(m.Forms, n.Forms)
	m.Episodes = union(m.Episodes, n.Episodes)
	if m.AppliesWhen == "" {
		m.AppliesWhen = n.AppliesWhen
	}
	m.Status = gateStatus(m)
	return m
}

func union(a, b []string) []string {
	out := append([]string(nil), a...)
	for _, x := range b {
		if !hasString(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// NameHit is an entity the user has called by a form, with its support.
type NameHit struct {
	Entity   string
	RecordID string
	Support  int // episodes behind it
	User     bool
}

// Names maps each surface form (lower case) to the entities it names, from
// active name records. Context assembly matches message n-grams against it.
func (s *MemoryStore) Names() map[string][]NameHit {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string][]NameHit{}
	for _, id := range s.order {
		r := s.recs[id]
		if r.Kind != "name" || r.Status != "active" || len(r.About) == 0 {
			continue
		}
		for _, f := range r.Forms {
			f = strings.ToLower(strings.TrimSpace(f))
			out[f] = append(out[f], NameHit{Entity: r.About[0], RecordID: r.ID, Support: len(r.Episodes), User: r.Source == "user"})
		}
	}
	return out
}

// Records returns the latest state of every record, in file order.
func (s *MemoryStore) Records() []MemoryRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]MemoryRecord, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, *s.recs[id])
	}
	return out
}

// ---------------------------------------------------------------------------
// Migration of v1 records
// ---------------------------------------------------------------------------

// MigrationChange is one thing the migration did, for the report.
type MigrationChange struct {
	ID, What string
}

// MigrateMemory brings v1 records up to the v2 rules. known reports whether
// a project scope names a real project (the world index); a scope that names
// none, like the bench's "project:repo", becomes global. It is pure: the
// caller decides whether to write the result.
func MigrateMemory(recs []MemoryRecord, known func(project string) bool) ([]MemoryRecord, []MigrationChange) {
	var log []MigrationChange
	note := func(id, f string, a ...any) { log = append(log, MigrationChange{id, fmt.Sprintf(f, a...)}) }
	out := make([]MemoryRecord, len(recs))
	copy(out, recs)

	// oldest first
	idx := make([]int, len(out))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return out[idx[a]].CreatedAt < out[idx[b]].CreatedAt })

	assignEpisodes(out, idx)
	repairScopes(out, known, note)
	mergeParaphrases(out, idx, note)

	for i := range out {
		r := &out[i]
		if !live(*r) {
			continue
		}
		if s := gateStatus(*r); s != r.Status {
			note(r.ID, "%s → %s (%q, %d episode(s))", r.Status, s, r.Key, len(r.Episodes))
			r.Status = s
		}
	}
	return out, log
}

// assignEpisodes gives each record its run: v1 lessons did not say which run
// they came from, but one run writes its lessons within seconds; a gap of over
// two minutes is a new run. byAge lists the records oldest first.
func assignEpisodes(out []MemoryRecord, byAge []int) {
	run, last := "", int64(0)
	for _, i := range byAge {
		r := &out[i]
		if r.CreatedAt-last > 120 || run == "" {
			run = "run@" + time.Unix(r.CreatedAt, 0).UTC().Format("20060102-1504")
		}
		last = r.CreatedAt
		if len(r.Episodes) == 0 && r.Source != "user" {
			r.Episodes = []string{run}
		}
	}
}

// repairScopes rejects quotes of the injected memory block and fixes scopes
// that name no real project or that belong to one judged run.
func repairScopes(out []MemoryRecord, known func(project string) bool, note func(id, f string, a ...any)) {
	for i := range out {
		r := &out[i]
		if r.Status != "active" && r.Status != "candidate" {
			continue
		}
		if quotesInjected(r.Text) {
			r.Status = "rejected"
			note(r.ID, "rejected: text is the injected memory block, not anyone's words")
			continue
		}
		if p, ok := strings.CutPrefix(r.Scope, "project:"); ok && known != nil && !known(p) {
			note(r.ID, "scope %s → global (no such project)", r.Scope)
			r.Scope = "global"
		}
		if r.Kind == "verdict" && r.Source == "judge" && strings.HasPrefix(r.Key, "run-") {
			r.Scope = "task:" + r.Key
			note(r.ID, "scope → %s (a judge's verdict on one run, not a standing preference)", r.Scope)
		}
		if strings.HasPrefix(r.Scope, "project:") && len(r.About) == 0 {
			r.About = []string{r.Scope}
		}
	}
}

// mergeParaphrases folds each cluster of paraphrases into its newest wording.
func mergeParaphrases(out []MemoryRecord, byAge []int, note func(id, f string, a ...any)) {
	used := map[int]bool{}
	for _, i := range byAge {
		if used[i] || !live(out[i]) || out[i].Kind == "verdict" || out[i].Kind == "name" {
			continue
		}
		cluster := paraphrases(out, byAge, used, i)
		if len(cluster) == 1 {
			continue
		}
		// The newest wording survives; the rest are superseded into it.
		keep := cluster[len(cluster)-1]
		for _, k := range cluster {
			used[k] = true
		}
		var merged []string
		for _, k := range cluster[:len(cluster)-1] {
			out[keep] = mergeRecords(out[keep], out[k])
			out[k].Status = "superseded"
			merged = append(merged, out[k].Key)
		}
		out[keep].Supersedes = out[cluster[0]].ID
		note(out[keep].ID, "merged %d paraphrases into %q: %s", len(merged), out[keep].Key, strings.Join(merged, ", "))
	}
}

// paraphrases is the cluster around seed: same kind and scope, each new member
// close to the seed and to every member already in.
func paraphrases(out []MemoryRecord, byAge []int, used map[int]bool, seed int) []int {
	cluster := []int{seed}
	for _, j := range byAge {
		if j == seed || used[j] || !live(out[j]) || out[j].Kind != out[seed].Kind || out[j].Scope != out[seed].Scope {
			continue
		}
		best, worst := 0.0, 1.0
		for _, k := range cluster {
			c := cosine(out[k].Vector, out[j].Vector)
			best, worst = max(best, c), min(worst, c)
		}
		if best >= paraphraseCos && worst >= clusterFloor {
			cluster = append(cluster, j)
		}
	}
	return cluster
}

func live(r MemoryRecord) bool { return r.Status == "active" || r.Status == "candidate" }

// RewriteMemory replaces the file at path with one line per record, after
// copying the old file to path.bak-<time>. It returns the backup's path.
func RewriteMemory(path string, recs []MemoryRecord) (string, error) {
	old, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	bak := path + ".bak-" + time.Now().Format("20060102-150405")
	if err := os.WriteFile(bak, old, 0o644); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, r := range recs {
		line, err := json.Marshal(r)
		if err != nil {
			return bak, err
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return bak, atomicfile.Write(path, []byte(b.String()), 0o644)
}

// sameName reports two name records for the same entity sharing a form.
func sameName(a, b MemoryRecord) bool {
	if len(a.About) == 0 || len(b.About) == 0 || a.About[0] != b.About[0] {
		return false
	}
	for _, f := range b.Forms {
		for _, g := range a.Forms {
			if strings.EqualFold(strings.TrimSpace(f), strings.TrimSpace(g)) {
				return true
			}
		}
	}
	return false
}

// Merge folds r into the live record id: the same memory said again, in
// other words or in another session. It keeps one record with the union of
// their support, so an inference seen in a second episode becomes active.
func (s *MemoryStore) Merge(ctx context.Context, id string, r MemoryRecord) (MemoryRecord, error) {
	r, err := s.prepare(ctx, r)
	if err != nil {
		return r, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.recs[id]
	if old == nil || !live(*old) {
		return r, fmt.Errorf("memory: no live record %s", id)
	}
	m := mergeRecords(*old, r)
	if err := s.appendLine(&m); err != nil {
		return r, err
	}
	s.put(&m)
	return m, nil
}

// Supersede stores r as the newer version of the live record id. An
// inference never replaces what the user said.
func (s *MemoryStore) Supersede(ctx context.Context, id string, r MemoryRecord) (MemoryRecord, error) {
	r, err := s.prepare(ctx, r)
	if err != nil {
		return r, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.recs[id]
	if old == nil || !live(*old) {
		return r, fmt.Errorf("memory: no live record %s", id)
	}
	if old.Source == "user" && r.Source != "user" {
		return r, fmt.Errorf("memory: an inference cannot replace the user's %s", id)
	}
	if r.Key == "" {
		r.Key = old.Key
	}
	r.ID, r.Supersedes = s.newID(), id
	o := *old
	o.Status = "superseded"
	for _, w := range []*MemoryRecord{&o, &r} {
		if err := s.appendLine(w); err != nil {
			return r, err
		}
		s.put(w)
	}
	return r, nil
}
