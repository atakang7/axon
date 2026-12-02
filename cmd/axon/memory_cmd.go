package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/atakang7/axon/v2"
)

// memoryCmd is `axon memory add|import|search`: the user's write channel to
// the memory track (his verdicts are the strongest records it holds).
func memoryCmd(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: axon memory add|import|search ...")
	}
	settings, err := axon.Load()
	if err != nil {
		return err
	}
	path := settings.Memory.Path
	if path == "" {
		path = axon.DefaultMemoryPath()
	}
	m, err := axon.OpenMemory(path, axon.NewEmbedder(settings))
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
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		r, err := m.Add(ctx, axon.MemoryRecord{Kind: *kind, Key: *key, Scope: *scope, Source: *source, Evidence: *evidence, Text: strings.Join(fs.Args(), " ")})
		if err != nil {
			return err
		}
		fmt.Printf("%s %s (%s)\n", r.ID, r.Status, path)
	case "import":
		// Markdown memory files with frontmatter (name, description, type).
		n := 0
		for _, dir := range args[1:] {
			files, _ := filepath.Glob(filepath.Join(dir, "*.md"))
			for _, f := range files {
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
		fmt.Printf("imported %d, %d active (%s)\n", n, m.Len(), path)
	case "search":
		for _, h := range m.Search(ctx, strings.Join(args[1:], " "), cwdProject(), 10) {
			fmt.Println(fmt.Sprintf("%.2f [%s %s %s]", h.Score, h.Rec.ID, h.Rec.Kind, h.Rec.Key), h.Rec.Text)
		}
	default:
		return fmt.Errorf("unknown memory command %q", args[0])
	}
	return nil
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
		text += " — " + strings.Join(w, " ")
	}
	info, _ := os.Stat(path)
	r := axon.MemoryRecord{Key: field("name"), Kind: kind, Scope: "project:" + filepath.Base(filepath.Dir(filepath.Dir(path))), Source: "user", Evidence: filepath.Base(path), Text: text}
	if info != nil {
		r.CreatedAt = info.ModTime().Unix()
	}
	return r, true
}

// cwdProject names the project the way the agent does: the working folder.
func cwdProject() string {
	wd, _ := os.Getwd()
	return filepath.Base(wd)
}
