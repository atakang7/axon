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
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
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

// UserDossier is what the user told Axon about themselves, kept on the stream
// as fact/<category>/<key>, with their name as fact/name. Unlike the
// conversation, it is only forgotten when they say so.
type UserDossier struct{ known *stream.Stream }

const (
	factPrefix = "fact/"
	nameKey    = factPrefix + "name"

	// TalkFacts is where the conversation keeps, by its small letters, each
	// line it picked up about the user. talkForgotten is what they asked to
	// forget: what was said before must not bring it back.
	TalkFacts     = "talk/fact/"
	talkForgotten = "talk/forgotten/"
)

// LoadDossier is the dossier on known. dir is where an Axon before the stream
// kept it.
func LoadDossier(known *stream.Stream, dir string) *UserDossier {
	importOld(known, dir)
	return &UserDossier{known}
}

// UserName is empty until it is known.
func (d *UserDossier) UserName() (name string) {
	d.known.Get(nameKey, &name)
	return name
}

func (d *UserDossier) entries(category string) []DossierEntry {
	out := []DossierEntry{}
	prefix := factPrefix + category + "/"
	for _, s := range d.known.All(prefix) {
		e := DossierEntry{Key: strings.TrimPrefix(s.Key, prefix), UpdatedAt: s.At}
		if s.Read(&e.Value) == nil {
			out = append(out, e)
		}
	}
	return out
}

// DossierSection is one category with its entries, for a person to read.
type DossierSection struct {
	Category string         `json:"category"`
	Title    string         `json:"title"`
	Entries  []DossierEntry `json:"entries"`
}

// List returns every category in reading order, empty ones too.
func (d *UserDossier) List() (userName string, sections []DossierSection) {
	for _, cat := range categoryOrder {
		sections = append(sections, DossierSection{Category: cat, Title: categoryTitles[cat], Entries: d.entries(cat)})
	}
	return d.UserName(), sections
}

// GuessName is the user's name as this computer has it. Whatever they told
// Axon, on any machine and at any time, wins.
func (d *UserDossier) GuessName(name string) {
	if name = strings.TrimSpace(name); name != "" && d.UserName() == "" {
		raw, _ := json.Marshal(name)
		_ = d.known.Bring(stream.Signal{Key: nameKey, At: time.Unix(0, 0).UTC(), Value: raw})
	}
}

// Upsert creates or updates a keyed personal fact inside category.
func (d *UserDossier) Upsert(category, key, value string) error {
	key, value = normalizeKey(key), strings.TrimSpace(value)
	if key == "" || value == "" {
		return errors.New("key and value are both needed; nothing was kept")
	}
	_ = d.known.Forget(talkForgotten+strings.ToLower(value), time.Time{}) // they told it again
	return d.known.Say(factPrefix+normalizeCategory(category)+"/"+key, value)
}

// Remove deletes a keyed entry (for example, an active_arc once completed), or
// the line the conversation picked up that key spells out.
func (d *UserDossier) Remove(category, key string) error {
	at := factPrefix + normalizeCategory(category) + "/" + normalizeKey(key)
	var line string
	if d.known.Get(at, &line); line == "" {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(key), "- "))
		at = TalkFacts + strings.ToLower(line)
		if _, ok := d.known.Signal(at); !ok || line == "" {
			return fmt.Errorf("nothing is kept under %s/%s; to forget a line of core memory, give the whole line as the key", category, key)
		}
	} else if normalizeCategory(category) == CatActiveArcs {
		line = "" // it is done, which is no reason not to speak of it
	}
	if line != "" {
		if err := d.known.Say(talkForgotten+strings.ToLower(line), line); err != nil {
			return err
		}
	}
	return d.known.Forget(at, time.Time{})
}

// Forgotten is what the user asked to forget since then, and has not told
// again, on known.
func Forgotten(known *stream.Stream, since time.Time) (lines []string) {
	for _, s := range known.All(talkForgotten) {
		var line string
		if !s.At.Before(since) && s.Read(&line) == nil {
			lines = append(lines, line)
		}
	}
	return lines
}

// FormatPrompt renders the evergreen personal dossier into a clean, compact block.
func (d *UserDossier) FormatPrompt() string {
	name, sections := d.List()
	var b strings.Builder
	for _, sec := range sections {
		if len(sec.Entries) == 0 {
			continue
		}
		fmt.Fprintf(&b, "  [%s]\n", sec.Title)
		for _, e := range sec.Entries {
			fmt.Fprintf(&b, "  - %s: %s\n", e.Key, e.Value)
		}
	}
	if name == "" && b.Len() == 0 {
		return ""
	}
	if name != "" {
		name += " — "
	}
	return "Personal Dossier (" + name + "evergreen truths, never forget):\n" + b.String() + "\n"
}

var workSections = []string{CatIdentity, CatPreferences, CatDevices, CatActiveArcs}

// ForWork is what a coding agent should know about the user: who they are, how
// they like things, and what they are busy with. People and feelings stay with
// the assistant they were told to.
func (d *UserDossier) ForWork() string {
	var b strings.Builder
	if name := d.UserName(); name != "" {
		fmt.Fprintf(&b, "- name: %s\n", name)
	}
	for _, cat := range workSections {
		for _, e := range d.entries(cat) {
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
		out := map[string]string{}
		if name := d.UserName(); name != "" {
			out["name"] = name
		}
		for _, cat := range workSections {
			for _, e := range d.entries(cat) {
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
