package persona

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// Engine unifies Tier 0 (UserDossier), Tier 2 (EpisodicJournal), and Tier 3
// (the projects) alongside the existing Tier 1 CompanionMemory.
type Engine struct {
	Dossier *UserDossier
	Journal *EpisodicJournal
	// Projects are the ones this machine offers, as its service lists them.
	Projects func() []control.Project
}

// Open initializes the personal knowledge engine rooted at voiceDir and
// automatically migrates any legacy memory.json facts into profile.json on
// first boot so zero user history is ever lost.
func Open(voiceDir, defaultUserName string, projects func() []control.Project) *Engine {
	dossier := LoadDossier(voiceDir)
	journal := LoadJournal(voiceDir)

	if voiceDir != "" && !dossier.Migrated {
		var legacy struct {
			Digest string   `json:"digest"`
			Facts  []string `json:"facts"`
		}
		if b, err := os.ReadFile(filepath.Join(voiceDir, "memory.json")); err == nil {
			if json.Unmarshal(b, &legacy) == nil && len(legacy.Facts) > 0 {
				dossier.MigrateFromLegacyFacts(defaultUserName, legacy.Facts)
				if strings.TrimSpace(legacy.Digest) != "" {
					_ = journal.Append(JournalEntry{
						At:      time.Now(),
						Summary: legacy.Digest,
						Facts:   legacy.Facts,
						Tags:    []string{"migrated"},
					})
				}
			}
		}
	}
	if dossier.UserName == "" && strings.TrimSpace(defaultUserName) != "" {
		dossier.SetUserName(defaultUserName)
	}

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
