package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/recall"

	"github.com/atakang7/axon/v2"
)

// buildWorld is recall.BuildWorld; a variable so tests can make it fail.
var buildWorld = recall.BuildWorld

// worldCmd is `axon world [--json] [--episodes N] [query]`: the derived index
// of the user's projects and sessions. With a query it prints the cards of
// the projects that name matches; without one, a line per project.
func worldCmd(args []string) error {
	fs := flag.NewFlagSet("world", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the whole index as JSON")
	episodes := fs.Int("episodes", 3, "recent episodes per card")
	if err := fs.Parse(args); err != nil {
		return err
	}
	settings, err := axon.Load()
	if err != nil {
		return err
	}
	start := time.Now()
	w, err := buildWorld(settings.World, axon.DataDir(settings))
	if err != nil {
		return err
	}
	took := time.Since(start)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(w)
	}
	if q := strings.Join(fs.Args(), " "); q != "" {
		matches := w.Find(q)
		if len(matches) == 0 {
			fmt.Printf("nothing in the world index is called %q\n", q)
		}
		for i, m := range matches {
			if i == 5 {
				break
			}
			fmt.Printf("%.2f via %s %q\n%s\n", m.Score, m.By.Source, m.By.Form, w.Card(m.Project.ID, *episodes))
		}
		return nil
	}
	for _, p := range w.Projects {
		var names []string
		if len(p.Names) > 1 {
			for _, n := range p.Names[1:] {
				names = append(names, n.Form)
			}
		}
		fmt.Printf("%-36s %s  %s\n", p.ID, p.Active.Format("2006-01-02"), strings.Join(names, ", "))
	}
	fmt.Printf("\n%d projects, %d episodes, built in %s\n", len(w.Projects), len(w.Episodes), took.Round(time.Millisecond))
	return nil
}
