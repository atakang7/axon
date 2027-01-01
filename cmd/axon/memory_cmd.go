package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/coder/host"
	"github.com/atakang7/axon/v2/plug/files"
	axon "github.com/atakang7/axon/v2/runtime"
)

// memoryCmd is `axon memory add|import|search`: the user's write channel to
// the memory track (his verdicts are the strongest records it holds).
func memoryCmd(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: axon memory add|import|search|list|migrate ...")
	}
	settings, err := axon.Load()
	if err != nil {
		return err
	}
	m, err := openMemory(settings, axon.NewEmbedder(settings))
	if err == nil {
		err = m.Away()
	}
	if err != nil {
		return err
	}
	ctx := context.Background()
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("add", flag.ContinueOnError)
		kind := fs.String("kind", "verdict", "taste | rule | verdict | lesson | state")
		key := fs.String("key", "", "topic key; same scope+key supersedes")
		scope := fs.String("scope", "global", "global | project:<name>")
		source := fs.String("source", "user", "user | test | brother | judge | worker")
		evidence := fs.String("evidence", "", "where it came from")
		about := fs.String("about", "", "comma list of entity ids, e.g. project:standard-ui")
		forms := fs.String("forms", "", "kind name: comma list of what you call it")
		applies := fs.String("applies-when", "", "when it applies, e.g. UI or visual work")
		quote := fs.String("quote", "", "your own words it rests on")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if *scope == "global" && *about != "" {
			*scope = "" // derive from --about
		}
		r, err := m.Add(ctx, axon.MemoryRecord{Kind: *kind, Key: *key, Scope: *scope, Source: *source, Evidence: *evidence,
			About: splitList(*about), Forms: splitList(*forms), AppliesWhen: *applies, Quote: *quote, Text: strings.Join(fs.Args(), " ")})
		if err != nil {
			return err
		}
		fmt.Printf("%s %s (%s)\n", r.ID, r.Status, m.Place())
	case "import":
		// Markdown memory files with frontmatter (name, description, type).
		n := 0
		for _, dir := range args[1:] {
			found, _ := filepath.Glob(filepath.Join(dir, "*.md"))
			for _, f := range found {
				r, ok := mdMemory(f)
				if !ok {
					continue
				}
				if _, err := m.Add(ctx, r); err != nil {
					return err
				}
				n++
			}
		}
		fmt.Printf("imported %d, %d active (%s)\n", n, m.Len(), m.Place())
	case "migrate":
		fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
		dry := fs.Bool("dry-run", false, "report only, write nothing")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		return migrateMemory(m, settings, *dry)
	case "list":
		for _, r := range m.Records() {
			if len(args) > 1 && args[1] != "all" && r.Status != args[1] {
				continue
			}
			fmt.Printf("%-15s %-10s %-24s %-7s %-7s %-28s %s\n", r.ID, r.Status, r.Scope, r.Source, r.Kind, r.Key, oneLineText(r.Text, 80))
		}
	case "search":
		for _, h := range m.Search(ctx, strings.Join(args[1:], " "), cwdProject(), 10) {
			fmt.Println(fmt.Sprintf("%.2f [%s %s %s]", h.Score, h.Rec.ID, h.Rec.Kind, h.Rec.Key), h.Rec.Text)
		}
	default:
		return fmt.Errorf("unknown memory command %q", args[0])
	}
	return nil
}

// openMemory opens the memory the agent of this folder has.
func openMemory(settings axon.Settings, embed axon.TextEmbedder) (*axon.MemoryStore, error) {
	manifest, _, _, err := host.LoadLaunchManifest(host.Options{})
	if err != nil {
		return nil, err
	}
	settings.Memory.Use = manifest.Storage.Memory.Use
	return axon.OpenMemoryPlug(settings, embed, nil)
}

// mdMemory reads one frontmatter memory file into a record.
func mdMemory(path string) (axon.MemoryRecord, bool) {
	data, err := os.ReadFile(path)
	if err != nil || filepath.Base(path) == "MEMORY.md" || strings.Contains(path, "job-form") { // personal form answers stay out
		return axon.MemoryRecord{}, false
	}
	s := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasPrefix(s, "---\n") {
		return axon.MemoryRecord{}, false
	}
	end := strings.Index(s[4:], "\n---")
	if end < 0 {
		return axon.MemoryRecord{}, false
	}
	front, body := s[4:4+end], strings.TrimSpace(s[4+end+4:])
	field := func(k string) string {
		for _, l := range strings.Split(front, "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, k+":") {
				return strings.Trim(strings.TrimSpace(l[len(k)+1:]), `"`)
			}
		}
		return ""
	}
	kind := map[string]string{"feedback": "rule", "user": "taste", "project": "state"}[field("type")]
	if kind == "" {
		return axon.MemoryRecord{}, false // references are pointers, not judgment
	}
	text := field("description")
	if w := strings.Fields(body); len(w) > 0 {
		if len(w) > 80 {
			w = w[:80]
		}
		if text != "" {
			text += " — " + strings.Join(w, " ")
		} else {
			text = strings.Join(w, " ")
		}
	}
	info, _ := os.Stat(path)
	r := axon.MemoryRecord{Key: field("name"), Kind: kind, Scope: "project:" + filepath.Base(filepath.Dir(filepath.Dir(path))), Source: "user", Evidence: filepath.Base(path), Text: text}
	if info != nil {
		r.CreatedAt = info.ModTime().Unix()
	}
	return r, true
}

func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

func oneLineText(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if n <= 0 {
		return ""
	}
	if r := []rune(s); len(r) > n {
		if n == 1 {
			return "…"
		}
		return string(r[:n-1]) + "…"
	}
	return s
}

// migrateMemory brings the store up to the v2 rules (memory_record.go). Project
// scopes are checked against the world index.
func migrateMemory(m *axon.MemoryStore, settings axon.Settings, dry bool) error {
	w, err := buildWorld(settings.World, axon.DataDir(settings))
	if err != nil {
		return err
	}
	known := func(p string) bool { return w.Project("project:"+strings.ToLower(p)) != nil }
	before := m.Records()
	after, changes := axon.MigrateMemory(before, known)
	for _, c := range changes {
		fmt.Printf("%-15s %s\n", c.ID, c.What)
	}
	count := func(rs []axon.MemoryRecord) map[string]int {
		n := map[string]int{}
		for _, r := range rs {
			n[r.Status]++
		}
		return n
	}
	fmt.Printf("\nbefore: %v\nafter:  %v\n", count(before), count(after))
	if dry {
		fmt.Println("dry run: nothing written")
		return nil
	}
	ctx := context.Background()
	bak := files.Memory(files.MemoryPath(settings) + ".bak-" + time.Now().Format("20060102-150405"))
	if err := bak.Write(ctx, before...); err != nil {
		return err
	}
	if err := m.Write(ctx, after...); err != nil {
		return err
	}
	fmt.Printf("written %s (backup %s)\n", m.Place(), bak)
	return nil
}

// cwdProject names the project the way the agent does: the working folder.
func cwdProject() string {
	wd, _ := os.Getwd()
	return filepath.Base(wd)
}
