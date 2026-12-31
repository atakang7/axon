package axon

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Episode is one axon session: what was done where.
type Episode struct {
	File    string    `json:"file"`
	Cwd     string    `json:"cwd"`
	Project string    `json:"project,omitempty"`
	Title   string    `json:"title,omitempty"`
	First   string    `json:"first,omitempty"` // first user message, trimmed
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
	Turns   int       `json:"turns"`
	Edited  []string  `json:"edited,omitempty"`
}

// ---------------------------------------------------------------------------
// Episodes
// ---------------------------------------------------------------------------

type episodeCache struct {
	Files map[string]cachedEpisode `json:"files"`
}

type cachedEpisode struct {
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	Episode *Episode  `json:"episode"` // nil: not a session file
}

// loadEpisodes reads every session file in dirs, reusing the cache for files
// whose size and mtime are unchanged (the session files run to tens of MB).
func loadEpisodes(dirs []string, cachePath string) ([]*Episode, error) {
	var cache episodeCache
	if b, err := os.ReadFile(cachePath); err == nil {
		_ = json.Unmarshal(b, &cache)
	}
	if cache.Files == nil {
		cache.Files = map[string]cachedEpisode{}
	}
	next := map[string]cachedEpisode{}
	var out []*Episode
	done := map[string]bool{}
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
		for _, f := range files {
			key := strings.ToLower(filepath.Clean(f))
			if done[key] || strings.HasSuffix(f, ".meta.json") {
				continue
			}
			done[key] = true
			st, err := os.Stat(f)
			if err != nil {
				continue
			}
			c, ok := cache.Files[key]
			if !ok || c.Size != st.Size() || !c.ModTime.Equal(st.ModTime()) {
				c = cachedEpisode{Size: st.Size(), ModTime: st.ModTime(), Episode: readEpisode(f, st.ModTime())}
			}
			next[key] = c
			if c.Episode != nil {
				out = append(out, c.Episode)
			}
		}
	}
	if b, err := json.Marshal(episodeCache{Files: next}); err == nil {
		_ = os.MkdirAll(filepath.Dir(cachePath), 0o755)
		_ = os.WriteFile(cachePath, b, 0o644)
	}
	return out, nil
}

func readEpisode(path string, mtime time.Time) *Episode {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var s struct {
		Cwd       string    `json:"cwd"`
		Title     string    `json:"title"`
		StartedAt time.Time `json:"started_at"`
		Turn      int       `json:"turn"`
		Messages  []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
		Edits []struct {
			Path string `json:"path"`
		} `json:"edits"`
	}
	if json.NewDecoder(bufio.NewReaderSize(f, 1<<16)).Decode(&s) != nil || s.Cwd == "" {
		return nil
	}
	e := &Episode{File: path, Cwd: s.Cwd, Title: strings.ToValidUTF8(s.Title, ""), Started: s.StartedAt, Ended: mtime, Turns: s.Turn}
	for _, m := range s.Messages {
		if m.Role != "user" {
			continue
		}
		if t := cleanUserText(m.Content); t != "" {
			e.First = clip(t, 160)
			break
		}
	}
	for _, ed := range s.Edits {
		rel := ed.Path
		if r, err := filepath.Rel(s.Cwd, ed.Path); err == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
		if !hasString(e.Edited, rel) {
			e.Edited = append(e.Edited, rel)
		}
	}
	return e
}

// injectedBlock matches context axon puts into user messages (<AXON_MEMORY>,
// <context>, ...): it is not what the user said.
var injectedBlock = regexp.MustCompile(`(?s)<([A-Za-z_][A-Za-z0-9_-]*)>.*?</([A-Za-z_][A-Za-z0-9_-]*)>`)

func cleanUserText(s string) string {
	s = injectedBlock.ReplaceAllStringFunc(s, func(m string) string {
		sub := injectedBlock.FindStringSubmatch(m)
		if sub[1] == sub[2] {
			return " "
		}
		return m
	})
	return strings.Join(strings.Fields(s), " ")
}

// Trivial reports an episode that did nothing worth recalling: a short
// exchange that edited no file (smoke tests, "reply with OK").
func (e *Episode) Trivial() bool { return len(e.Edited) == 0 && e.Turns <= 3 }

// EpisodesFor returns the newest n non-trivial episodes of a project.
func (w *World) EpisodesFor(id string, n int) []*Episode {
	var out []*Episode
	for _, e := range w.Episodes {
		if e.Project == id && !e.Trivial() {
			out = append(out, e)
			if len(out) == n {
				break
			}
		}
	}
	return out
}
