package persona

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Engine unifies Tier 0 (UserDossier), Tier 2 (EpisodicJournal), and Tier 3
// (ProjectMap) alongside the existing Tier 1 CompanionMemory.
type Engine struct {
	Dossier  *UserDossier
	Journal  *EpisodicJournal
	Projects *ProjectMap
}

// Open initializes the personal knowledge engine rooted at voiceDir and
// automatically migrates any legacy memory.json facts into profile.json on
// first boot so zero user history is ever lost.
func Open(voiceDir, defaultUserName string, projectRoots ...string) *Engine {
	dossier := LoadDossier(voiceDir)
	journal := LoadJournal(voiceDir)
	projects := NewProjectMap(projectRoots...)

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
		b.WriteString(e.Projects.FormatCompact(8))
	}
	return b.String()
}
