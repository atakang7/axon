package recall

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/settings"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, body := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func worldFixture(t *testing.T) (settings.WorldSettings, string, string) {
	t.Helper()
	root := t.TempDir()
	data := t.TempDir()
	writeFiles(t, root, map[string]string{
		// A Next.js app whose README opens with HTML.
		"standard-ui/.git/HEAD":    "ref: refs/heads/main\n",
		"standard-ui/.git/config":  "[core]\n\tbare = false\n[remote \"origin\"]\n\turl = https://github.com/atakang7/standard-ui.git\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n",
		"standard-ui/package.json": `{"name":"standard-ui","dependencies":{"next":"14"}}`,
		"standard-ui/README.md":    "<p align=\"center\"><img src=\"x.png\"></p>\n<h1 align=\"center\">standard-ui</h1>\n\nA control surface for coding agents, in the browser.\n",
		// Two copies of the website: one serves the domain.
		"atakangul/.git/HEAD":                   "ref: refs/heads/master\n",
		"atakangul/.git/config":                 "[remote \"origin\"]\n\turl = git@github.com:atakang7/atakangul.git\n",
		"atakangul/astro.config.mjs":            "export default defineConfig({\n  site: 'https://atakangul.com',\n});\n",
		"atakangul/package.json":                `{"name":"atakangul","devDependencies":{"astro":"4"}}`,
		"atakangul-v2/.git":                     "gitdir: ../atakangul/.git/worktrees/v2\n",
		"atakangul/.git/worktrees/v2/HEAD":      "ref: refs/heads/v2\n",
		"atakangul/.git/worktrees/v2/commondir": "../..\n",
		// A Go module with a major-version suffix and a markdown title.
		"axon/go.mod":    "module github.com/atakang7/axon/v2\n\ngo 1.22\n",
		"axon/README.md": "# Axon\n\n[![ci](b.svg)](x)\n\nAxon is a coding agent runtime written in Go.\n",
		// Neither git nor manifest: not a project.
		"notes/todo.txt": "x",
	})
	sessions := filepath.Join(data, "sessions")
	sess := func(name, cwd, title, first string, edits []string, mtime time.Time) {
		var ed []map[string]string
		for _, e := range edits {
			ed = append(ed, map[string]string{"path": e, "before": "old"})
		}
		b, _ := json.Marshal(map[string]any{
			"id": name, "cwd": cwd, "title": title, "turn": 3,
			"started_at": mtime.Add(-time.Hour),
			"messages": []map[string]string{
				{"role": "system", "content": "You are axon."},
				{"role": "user", "content": first},
			},
			"edits": ed,
		})
		writeFiles(t, sessions, map[string]string{name + ".json": string(b)})
		_ = os.Chtimes(filepath.Join(sessions, name+".json"), mtime, mtime)
	}
	now := time.Now()
	ui := filepath.Join(root, "standard-ui")
	sess("ui-old", ui, "Old work", "old", nil, now.Add(-48*time.Hour))
	sess("ui-new", filepath.Join(ui, "app"), "", "<AXON_MEMORY>\nmemory text\n</AXON_MEMORY>\ncolors are broken fix it", []string{filepath.Join(ui, "app", "globals.css")}, now.Add(-time.Hour))
	sess("elsewhere", t.TempDir(), "Unrelated", "hi", nil, now)
	writeFiles(t, ui, map[string]string{
		".standard-ui/axon/sessions/abc-main.json": `{"cwd":` + jsonString(ui) + `,"title":"from the ui","turn":1,"messages":[]}`,
		".standard-ui/axon/sessions/abc.meta.json": `{"cwd":` + jsonString(ui) + `}`,
	})
	return settings.WorldSettings{Roots: []string{root}}, data, root
}

func jsonString(s string) string { b, _ := json.Marshal(s); return string(b) }

func TestWorldProjects(t *testing.T) {
	ws, data, _ := worldFixture(t)
	w, err := BuildWorld(ws, data)
	if err != nil {
		t.Fatal(err)
	}
	if len(w.Projects) != 4 {
		var ids []string
		for _, p := range w.Projects {
			ids = append(ids, p.ID)
		}
		t.Fatalf("projects = %v, want 4 (notes is not a project)", ids)
	}
	ui := w.Project("project:standard-ui")
	if ui.Remote != "github.com/atakang7/standard-ui" || ui.Branch != "main" {
		t.Errorf("standard-ui remote/branch = %q %q", ui.Remote, ui.Branch)
	}
	if !strings.Contains(strings.Join(ui.Stack, ","), "next") || ui.Summary != "A control surface for coding agents, in the browser." {
		t.Errorf("standard-ui stack/summary = %v %q", ui.Stack, ui.Summary)
	}
	site := w.Project("project:atakangul")
	if site.Remote != "github.com/atakang7/atakangul" || len(site.Domains) != 1 || site.Domains[0] != "atakangul.com" {
		t.Errorf("atakangul remote/domains = %q %v", site.Remote, site.Domains)
	}
	v2 := w.Project("project:atakangul-v2")
	if v2.Remote != site.Remote || v2.Branch != "v2" {
		t.Errorf("worktree remote/branch = %q %q", v2.Remote, v2.Branch)
	}
	if len(site.SameRepo) != 1 || site.SameRepo[0] != v2.ID {
		t.Errorf("same repo = %v", site.SameRepo)
	}
	ax := w.Project("project:axon")
	names := map[string]string{}
	for _, n := range ax.Names {
		names[n.Form] = n.Source
	}
	if names["Axon"] != "" { // "axon" from dir already covers it, case-insensitively
		t.Errorf("duplicate name: %v", ax.Names)
	}
	if names["axon"] != "dir,module,readme" || ax.Summary != "Axon is a coding agent runtime written in Go." {
		t.Errorf("axon names/summary = %v %q", ax.Names, ax.Summary)
	}
}

func TestWorldEpisodes(t *testing.T) {
	ws, data, _ := worldFixture(t)
	w, err := BuildWorld(ws, data)
	if err != nil {
		t.Fatal(err)
	}
	var eps []*Episode
	for _, e := range w.Episodes {
		if e.Project == "project:standard-ui" {
			eps = append(eps, e)
		}
	}
	if got := w.EpisodesFor("project:standard-ui", 10); len(got) != 1 {
		t.Errorf("non-trivial episodes = %d, want 1", len(got))
	}
	if len(eps) != 3 {
		t.Fatalf("standard-ui episodes = %d, want 3 (two data-dir, one .standard-ui, no meta)", len(eps))
	}
	var newest *Episode
	for _, e := range eps {
		if e.Title == "" {
			newest = e
		}
	}
	if newest.First != "colors are broken fix it" {
		t.Errorf("first = %q: injected block must be stripped", newest.First)
	}
	if len(newest.Edited) != 1 || newest.Edited[0] != "globals.css" {
		t.Errorf("edited = %v (relative to cwd)", newest.Edited)
	}
	for _, e := range w.Episodes {
		if e.Title == "Unrelated" && e.Project != "" {
			t.Errorf("unrelated session linked to %s", e.Project)
		}
	}
	card := w.Card("project:standard-ui", 2)
	for _, want := range []string{"standard-ui (dir,remote,package,readme)", "next", "colors are broken fix it", "globals.css"} {
		if !strings.Contains(card, want) {
			t.Errorf("card missing %q:\n%s", want, card)
		}
	}
}

func TestWorldEpisodeCache(t *testing.T) {
	ws, data, _ := worldFixture(t)
	if _, err := BuildWorld(ws, data); err != nil {
		t.Fatal(err)
	}
	// A cached file is not reparsed: corrupt it without changing size/mtime.
	f := filepath.Join(data, "sessions", "ui-old.json")
	st, _ := os.Stat(f)
	b, _ := os.ReadFile(f)
	for i := range b {
		b[i] = ' '
	}
	_ = os.WriteFile(f, b, 0o644)
	_ = os.Chtimes(f, st.ModTime(), st.ModTime())
	w, err := BuildWorld(ws, data)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range w.Episodes {
		found = found || e.Title == "Old work"
	}
	if !found {
		t.Error("cached episode was reparsed instead of reused")
	}
}

func TestWorldFind(t *testing.T) {
	ws, data, _ := worldFixture(t)
	w, _ := BuildWorld(ws, data)
	m := w.Find("atakangul.com")
	if len(m) == 0 || m[0].Project.ID != "project:atakangul" || m[0].By.Source != "domain" {
		t.Errorf("find domain = %+v", m)
	}
	m = w.Find("stan")
	if len(m) == 0 || m[0].Project.ID != "project:standard-ui" || m[0].Score >= 1 {
		t.Errorf("find prefix = %+v (a prefix is a candidate, never certain)", m)
	}
}

func TestNormRemote(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/a/b.git":          "github.com/a/b",
		"git@github.com:a/b.git":              "github.com/a/b",
		"ssh://git@gitlab.com/g/s/r":          "gitlab.com/g/s/r",
		"https://user:tok@github.com/a/b.git": "github.com/a/b",
	} {
		if got := normRemote(in); got != want {
			t.Errorf("normRemote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWorldMovedProject(t *testing.T) {
	ws, data, root := worldFixture(t)
	w, _ := BuildWorld(ws, data)
	gone := filepath.Join(filepath.Dir(root), "no-longer-here", "standard-ui", "app")
	if got := w.projectFor(gone); got != "project:standard-ui" {
		t.Errorf("moved cwd linked to %q", got)
	}
	if got := w.projectFor(t.TempDir()); got != "" {
		t.Errorf("existing unrelated cwd linked to %q", got)
	}
}
