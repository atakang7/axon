package persona

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"

	"github.com/atakang7/axon/v2/internal/stream"
)

// importOld brings in what an Axon before the stream kept in files. What was
// said or forgotten since is newer, so doing it again changes nothing.
func importOld(known *stream.Stream, dir string) {
	var all []stream.Signal
	used := map[string]bool{}
	bring := func(cat, key, value string, at time.Time) {
		k := factPrefix + normalizeCategory(cat) + "/" + normalizeKey(key)
		for n, first := 2, k; used[k]; n++ {
			k = fmt.Sprintf("%s_%d", first, n)
		}
		used[k] = true
		raw, _ := json.Marshal(value)
		all = append(all, stream.Signal{Key: k, At: at.UTC().Round(0), Value: raw})
	}
	read := func(name string, v any) time.Time {
		file := filepath.Join(dir, name)
		info, err := os.Stat(file)
		if err != nil {
			return time.Time{}
		}
		if data, err := atomicfile.Read(file); err != nil || json.Unmarshal(data, v) != nil {
			return time.Time{}
		}
		return info.ModTime()
	}
	var profile struct {
		UserName string                    `json:"user_name"`
		Sections map[string][]DossierEntry `json:"sections"`
		Migrated bool                      `json:"migrated"`
	}
	if at := read("profile.json", &profile); !at.IsZero() {
		for cat, list := range profile.Sections {
			for _, e := range list {
				bring(cat, e.Key, e.Value, e.UpdatedAt)
			}
		}
		(&UserDossier{known}).GuessName(profile.UserName)
	}
	if !profile.Migrated { // older still: a flat list next to the conversation
		var flat struct {
			Facts []string `json:"facts"`
		}
		at := read("memory.json", &flat)
		for i, f := range flat.Facts {
			if f = strings.TrimSpace(f); f != "" {
				cat, key := classifyLegacyFact(i, f)
				bring(cat, key, f, at)
			}
		}
	}
	_ = known.Bring(all...)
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
