// Package persona implements Axon Voice's 4-tier personal knowledge engine:
//   - Tier 0: Evergreen structured UserDossier (never evicted by transient tasks)
//   - Tier 1: Hot conversational window & organic emotional wave (mood/energy/depth)
//   - Tier 2: Rolling digest + searchable append-only EpisodicJournal
//   - Tier 3: The projects this machine offers & Axon Memory v2 bridge
//
// It imports zero audio, HTTP, or OS-specific packages.
package persona

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// Category partitions permanent knowledge about the user from temporary arcs.
const (
	CatIdentity    = "identity"              // name, languages, core worldview, communication style
	CatPeople      = "people"                // family, friends, collaborators, pets
	CatDevices     = "devices_and_rituals"   // PC, TVs, audio/video rituals, daily setups
	CatPreferences = "preferences_and_rules" // operator rules, coding tastes, companion cues
	CatCare        = "emotional_care"        // grounding frameworks, sensitivities, support style
	CatActiveArcs  = "active_arcs"           // current multi-day projects/exams (pruned when finished)
)

var categoryOrder = []string{
	CatIdentity,
	CatPeople,
	CatDevices,
	CatPreferences,
	CatCare,
	CatActiveArcs,
}

var categoryTitles = map[string]string{
	CatIdentity:    "Identity & Communication",
	CatPeople:      "Important People",
	CatDevices:     "Devices, Environment & Rituals",
	CatPreferences: "Preferences & Operator Rules",
	CatCare:        "Emotional Grounding & Care",
	CatActiveArcs:  "Active Current Arcs",
}

// DossierEntry is one keyed, updatable fact inside a dossier category.
type DossierEntry struct {
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	UpdatedAt time.Time `json:"updated_at"`
}

// UserDossier stores evergreen structured personal knowledge in profile.json.
// Unlike a flat FIFO bullet list, transient task chatter never evicts permanent
// truths about who the user is.
type UserDossier struct {
	mu       sync.Mutex
	path     string
	seen     time.Time                 // the file version in memory
	UserName string                    `json:"user_name,omitempty"`
	Sections map[string][]DossierEntry `json:"sections"`
	Migrated bool                      `json:"migrated,omitempty"`
	// Removed is when "category/key" was forgotten, so that another of the
	// user's machines does not bring it back.
	Removed map[string]time.Time `json:"removed,omitempty"`
}

// LoadDossier loads dir/profile.json or initializes a clean dossier.
func LoadDossier(dir string) *UserDossier {
	d := &UserDossier{
		Sections: make(map[string][]DossierEntry),
	}
	if dir != "" {
		d.path = filepath.Join(dir, "profile.json")
		d.reloadLocked()
	}
	if d.Sections == nil {
		d.Sections = make(map[string][]DossierEntry)
	}
	return d
}

// reloadLocked takes in what another process saved: voice and Control Center
// both edit this file, and neither may undo the other. A file that does not
// parse is left out, so what is in memory stays.
func (d *UserDossier) reloadLocked() {
	if d.path == "" {
		return
	}
	info, err := os.Stat(d.path)
	if err != nil || info.ModTime().Equal(d.seen) {
		return
	}
	b, err := os.ReadFile(d.path)
	if err != nil {
		return
	}
	var f struct {
		UserName string                    `json:"user_name"`
		Sections map[string][]DossierEntry `json:"sections"`
		Migrated bool                      `json:"migrated"`
		Removed  map[string]time.Time      `json:"removed"`
	}
	if json.Unmarshal(b, &f) != nil {
		return
	}
	if f.Sections == nil {
		f.Sections = map[string][]DossierEntry{}
	}
	d.UserName, d.Sections, d.Migrated, d.seen = f.UserName, f.Sections, f.Migrated, info.ModTime()
	d.Removed = f.Removed
}

// DossierSection is one category with its entries, for a person to read.
type DossierSection struct {
	Category string         `json:"category"`
	Title    string         `json:"title"`
	Entries  []DossierEntry `json:"entries"`
}

// List returns every category in reading order, empty ones too.
func (d *UserDossier) List() (userName string, sections []DossierSection) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	for _, cat := range categoryOrder {
		sections = append(sections, DossierSection{Category: cat, Title: categoryTitles[cat],
			Entries: append([]DossierEntry{}, d.Sections[cat]...)})
	}
	return d.UserName, sections
}

// SetUserName sets the user's primary name.
func (d *UserDossier) SetUserName(name string) {
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	d.UserName = name
	d.saveLocked()
}

// Upsert creates or updates a keyed personal fact inside category.
func (d *UserDossier) Upsert(category, key, value string) {
	category = normalizeCategory(category)
	key = normalizeKey(key)
	value = strings.TrimSpace(value)
	if key == "" || value == "" {
		return
	}
	now := time.Now()
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	list := d.Sections[category]
	for i := range list {
		if strings.EqualFold(list[i].Key, key) {
			list[i].Value = value
			list[i].UpdatedAt = now
			d.Sections[category] = list
			d.saveLocked()
			return
		}
	}
	d.Sections[category] = append(list, DossierEntry{
		Key:       key,
		Value:     value,
		UpdatedAt: now,
	})
	d.saveLocked()
}

// Remove deletes a keyed entry (for example, an active_arc once completed).
func (d *UserDossier) Remove(category, key string) bool {
	category = normalizeCategory(category)
	key = normalizeKey(key)
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	list := d.Sections[category]
	for i := range list {
		if was := list[i].Key; strings.EqualFold(was, key) {
			d.Sections[category] = append(list[:i], list[i+1:]...)
			if d.Removed == nil {
				d.Removed = map[string]time.Time{}
			}
			d.Removed[category+"/"+strings.ToLower(was)] = time.Now()
			d.saveLocked()
			return true
		}
	}
	return false
}

// MigrateFromLegacyFacts classifies flat legacy memory.json facts into permanent
// structured sections once, preserving 100% of previously learned personal facts.
func (d *UserDossier) MigrateFromLegacyFacts(userName string, facts []string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	if d.UserName == "" && strings.TrimSpace(userName) != "" {
		d.UserName = strings.TrimSpace(userName)
	}
	if d.Migrated || len(facts) == 0 {
		return 0
	}
	existing := map[string]bool{}
	for _, entries := range d.Sections {
		for _, e := range entries {
			existing[strings.ToLower(strings.TrimSpace(e.Value))] = true
		}
	}
	added := 0
	now := time.Now()
	for idx, raw := range facts {
		val := strings.TrimSpace(raw)
		if val == "" || existing[strings.ToLower(val)] {
			continue
		}
		existing[strings.ToLower(val)] = true
		cat, key := classifyLegacyFact(idx, val)
		d.Sections[cat] = append(d.Sections[cat], DossierEntry{
			Key:       key,
			Value:     val,
			UpdatedAt: now,
		})
		added++
	}
	d.Migrated = true
	d.saveLocked()
	return added
}

// FormatPrompt renders the evergreen personal dossier into a clean, compact block.
func (d *UserDossier) FormatPrompt() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()

	total := 0
	for _, list := range d.Sections {
		total += len(list)
	}
	if d.UserName == "" && total == 0 {
		return ""
	}

	var b strings.Builder
	if d.UserName != "" {
		fmt.Fprintf(&b, "Personal Dossier (%s — evergreen truths, never forget):\n", d.UserName)
	} else {
		b.WriteString("Personal Dossier (evergreen truths, never forget):\n")
	}
	for _, cat := range categoryOrder {
		entries := d.Sections[cat]
		if len(entries) == 0 {
			continue
		}
		title := categoryTitles[cat]
		if title == "" {
			title = cat
		}
		fmt.Fprintf(&b, "  [%s]\n", title)
		for _, e := range entries {
			fmt.Fprintf(&b, "  - %s: %s\n", e.Key, e.Value)
		}
	}
	b.WriteByte('\n')
	return b.String()
}

var workSections = []string{CatIdentity, CatPreferences, CatDevices, CatActiveArcs}

// ForWork is what a coding agent should know about the user: who they are, how
// they like things, and what they are busy with. People and feelings stay with
// the assistant they were told to.
func (d *UserDossier) ForWork() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reloadLocked()
	var b strings.Builder
	if d.UserName != "" {
		fmt.Fprintf(&b, "- name: %s\n", d.UserName)
	}
	for _, cat := range workSections {
		for _, e := range d.Sections[cat] {
			fmt.Fprintf(&b, "- %s: %s\n", e.Key, e.Value)
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "[What the user already told Axon. Never ask for it again. What they say now, and the project's own rules, come first.]\n" + b.String()
}

// NewForWork watches what ForWork said just now. The function it returns says
// what has changed since, wherever the user said it, or nothing.
func (d *UserDossier) NewForWork() func() string {
	facts := func() map[string]string {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.reloadLocked()
		out := map[string]string{}
		if d.UserName != "" {
			out["name"] = d.UserName
		}
		for _, cat := range workSections {
			for _, e := range d.Sections[cat] {
				out[e.Key] = e.Value
			}
		}
		return out
	}
	before := facts()
	return func() string {
		now := facts()
		var lines []string
		for k, v := range now {
			if old, ok := before[k]; !ok || old != v {
				lines = append(lines, fmt.Sprintf("- %s: %s", k, v))
			}
		}
		for k := range before {
			if _, ok := now[k]; !ok {
				lines = append(lines, fmt.Sprintf("- %s: no longer true", k))
			}
		}
		if len(lines) == 0 {
			return ""
		}
		sort.Strings(lines)
		return "[The user has told Axon since you started, here or elsewhere. It replaces what you knew:\n" + strings.Join(lines, "\n") + "]"
	}
}

func (d *UserDossier) saveLocked() {
	if d.path == "" {
		return
	}
	_ = os.MkdirAll(filepath.Dir(d.path), 0o700)
	if b, err := json.MarshalIndent(d, "", "  "); err == nil {
		if atomicfile.Write(d.path, b, 0o600) == nil {
			if info, err := os.Stat(d.path); err == nil {
				d.seen = info.ModTime()
			}
		}
	}
}

func normalizeCategory(c string) string {
	c = strings.ToLower(strings.TrimSpace(c))
	switch c {
	case CatIdentity, "bio", "self", "language":
		return CatIdentity
	case CatPeople, "family", "friends", "relationships":
		return CatPeople
	case CatDevices, "devices", "rituals", "setup", "hardware", "tv", "pc":
		return CatDevices
	case CatPreferences, "preferences", "rules", "style", "vibe", "companion":
		return CatPreferences
	case CatCare, "care", "anxiety", "emotions", "grounding", "health":
		return CatCare
	case CatActiveArcs, "arcs", "tasks", "projects", "goals", "current":
		return CatActiveArcs
	default:
		return CatPreferences
	}
}

func normalizeKey(k string) string {
	k = strings.ToLower(strings.TrimSpace(k))
	k = strings.ReplaceAll(k, " ", "_")
	if len(k) > 48 {
		k = strings.ToValidUTF8(k[:48], "")
	}
	return k
}

func classifyLegacyFact(idx int, text string) (cat, key string) {
	low := strings.ToLower(text)
	words := slugWords(low, 4)
	if words == "" {
		words = fmt.Sprintf("fact_%d", idx+1)
	}
	switch {
	case strings.Contains(low, "dad") || strings.Contains(low, "family") || strings.Contains(low, "friend"):
		return CatPeople, words
	case strings.Contains(low, "anxi") || strings.Contains(low, "flood") || strings.Contains(low, "happiness trap") || strings.Contains(low, "just love") || strings.Contains(low, "vulnerable"):
		return CatCare, words
	case strings.Contains(low, "samsung") || strings.Contains(low, "tizen") || strings.Contains(low, "google tv") || strings.Contains(low, "sunny morning") || strings.Contains(low, "2160p") || strings.Contains(low, "volume"):
		return CatDevices, words
	case strings.Contains(low, "english") || strings.Contains(low, "turkish") || strings.Contains(low, "open-source") || strings.Contains(low, "walled garden"):
		return CatIdentity, words
	case strings.Contains(low, "blog") || strings.Contains(low, "300-slide") || strings.Contains(low, "exam") || strings.Contains(low, "render.com"):
		return CatActiveArcs, words
	default:
		return CatPreferences, words
	}
}

func slugWords(low string, maxWords int) string {
	stop := map[string]bool{
		"user": true, "users": true, "user's": true, "wants": true, "likes": true,
		"the": true, "and": true, "for": true, "with": true, "that": true, "when": true,
		"axon": true, "should": true, "into": true, "from": true, "have": true, "has": true,
	}
	var picked []string
	var cur strings.Builder
	flush := func() {
		w := cur.String()
		cur.Reset()
		if len(w) >= 3 && !stop[w] {
			picked = append(picked, w)
		}
	}
	for _, r := range low {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else {
			flush()
			if len(picked) >= maxWords {
				break
			}
		}
	}
	if len(picked) < maxWords {
		flush()
	}
	sort.SliceStable(picked, func(i, j int) bool { return i < j })
	return strings.Join(picked, "_")
}
