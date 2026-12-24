package persona

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/stream"
)

// Engine unifies Tier 0 (UserDossier), Tier 2 (EpisodicJournal), and Tier 3
// (the projects) alongside the existing Tier 1 CompanionMemory.
type Engine struct {
	Dossier *UserDossier
	Journal *EpisodicJournal
	// Projects are the ones this machine offers, as its service lists them.
	Projects func() []control.Project
}

// Open is the personal knowledge on known, with what an Axon before the stream
// kept in voiceDir.
func Open(known *stream.Stream, voiceDir, defaultUserName string, projects func() []control.Project) *Engine {
	dossier, journal := LoadDossier(known, voiceDir), LoadJournal(voiceDir)
	dossier.GuessName(defaultUserName)
	return &Engine{
		Dossier:  dossier,
		Journal:  journal,
		Projects: projects,
	}
}

// RecordFold archives a folded conversation digest and extracted facts into the
// searchable long-term EpisodicJournal.
func (e *Engine) RecordFold(digest string, facts []string) {
	if e == nil || e.Journal == nil {
		return
	}
	_ = e.Journal.Append(JournalEntry{
		At:      time.Now(),
		Summary: digest,
		Facts:   facts,
	})
}

// Recall is what the journal has about query, without what the user asked to
// forget. A summary may still mention that, so it comes along too.
func (e *Engine) Recall(query string, limit int) (hits []JournalEntry, forgotten []string) {
	if e == nil || e.Journal == nil {
		return nil, nil
	}
	if e.Dossier != nil {
		forgotten = Forgotten(e.Dossier.known, time.Time{})
	}
	for _, h := range e.Journal.Search(query, limit) {
		h.Facts = slices.DeleteFunc(slices.Clone(h.Facts), func(f string) bool {
			return slices.ContainsFunc(forgotten, func(g string) bool { return strings.EqualFold(strings.TrimSpace(f), g) })
		})
		if h.Summary != "" || len(h.Facts) > 0 {
			hits = append(hits, h)
		}
	}
	return hits, forgotten
}

// FormatKnowledgeBlock returns the evergreen dossier + compact local project map
// ready to combine with Tier 1 CompanionMemory context.
func (e *Engine) FormatKnowledgeBlock() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	if e.Dossier != nil {
		b.WriteString(e.Dossier.FormatPrompt())
	}
	if e.Projects != nil {
		writeProjects(&b, e.Projects(), 8)
	}
	return b.String()
}

// writeProjects names the projects worked on last.
func writeProjects(b *strings.Builder, list []control.Project, most int) {
	if len(list) == 0 {
		return
	}
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(x, y control.Project) int { return y.Updated.Compare(x.Updated) })
	b.WriteString("Known local projects on this PC:\n")
	for _, p := range list[:min(most, len(list))] {
		fmt.Fprintf(b, "- %s (%s", p.Name, p.Path)
		if p.Branch != "" {
			fmt.Fprintf(b, ", branch %s", p.Branch)
		}
		if len(p.Stack) > 0 {
			fmt.Fprintf(b, ", %s", strings.Join(p.Stack, "/"))
		}
		b.WriteString(")\n")
	}
	if more := len(list) - most; more > 0 {
		fmt.Fprintf(b, "  (+%d more: recall_memory with include_projects)\n", more)
	}
	b.WriteByte('\n')
}
