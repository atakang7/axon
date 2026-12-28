package recall

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/settings"
)

// realMemoryPath is the user's store (TestMain points AXON_MEMORY elsewhere).
func realMemoryPath() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "axon", "memory.jsonl")
}

func fixtureWorld() *World {
	now := time.Now()
	return &World{Projects: []*Project{
		{ID: "project:standard-ui", Path: `C:\p\standard-ui`, Names: []Name{{"standard-ui", "dir"}}, Stack: []string{"next", "tailwind"}, Active: now},
		{ID: "project:atakangul", Path: `C:\p\atakangul`, Names: []Name{{"atakangul", "dir"}}, Remote: "github.com/atakang7/atakangul", Domains: []string{"atakangul.com"}, Active: now},
		{ID: "project:atakangul-v2", Path: `C:\p\atakangul-v2`, Names: []Name{{"atakangul-v2", "dir"}}, Remote: "github.com/atakang7/atakangul", Domains: []string{"atakangul.com"}, Active: now.AddDate(0, -3, 0)},
		{ID: "project:blog-static", Path: `C:\p\blog-static`, Names: []Name{{"blog-static", "dir"}}, Domains: []string{"blog.example.org"}, Active: now.AddDate(-1, 0, 0)},
		{ID: "project:cache-lab", Path: `C:\p\cache-lab`, Names: []Name{{"cache-lab", "dir"}}, Active: now},
		{ID: "project:leblebi", Path: `C:\p\leblebi`, Names: []Name{{"leblebi", "dir"}}, Active: now},
	}, Episodes: []*Episode{
		{Project: "project:standard-ui", Title: "chat sidebar colors", Ended: now, Turns: 12, Edited: []string{"globals.css", "chat-sidebar.tsx"}},
	}}
}

func TestAssembleResolves(t *testing.T) {
	ctx := context.Background()
	mem, _ := OpenMemory(filepath.Join(t.TempDir(), "m.jsonl"), nil)
	mem.Add(ctx, MemoryRecord{Kind: "taste", Key: "ui-bar", Text: "Strong product design, Google/OpenAI/Anthropic grade; decide, don't ask.", AppliesWhen: "UI or visual design work", Quote: "strong product design"})
	mem.Add(ctx, MemoryRecord{Kind: "name", Key: "leb", Forms: []string{"leb"}, About: []string{"project:leblebi"}, Quote: "leb is done?"})
	mem.Add(ctx, MemoryRecord{Kind: "name", Key: "site", Forms: []string{"the site"}, About: []string{"project:atakangul"}, Quote: "the site"})
	a := &Assembler{World: fixtureWorld(), Mem: mem}

	cases := []struct {
		msg, focus, want string
		confident        bool
	}{
		{"hey stan colors are broken fix it", "", "project:standard-ui", true},
		{"stnadard-ui is broken", "", "project:standard-ui", true},
		{"leb is done?", "", "project:leblebi", true},
		{"https://atakangul.com/blog is down", "", "project:atakangul", true},
		{"update the site", "", "project:atakangul", true},
		{"update my website", "", "project:atakangul", false},
		{"is it fixed", "project:cache-lab", "project:cache-lab", true},
		{"fix C:\\p\\leblebi\\main.go", "", "project:leblebi", true},
	}
	for _, c := range cases {
		var focus []string
		if c.focus != "" {
			focus = []string{c.focus}
		}
		x := a.Assemble(ctx, Turn{Message: c.msg, Focus: focus})
		if len(x.Refs) == 0 || x.Refs[0].Candidates[0].Entity != c.want || x.Refs[0].Confident() != c.confident {
			t.Errorf("%q: refs %+v, want %s confident=%v", c.msg, x.Refs, c.want, c.confident)
		}
	}

	x := a.Assemble(ctx, Turn{Message: "hey stan colors are broken fix it"})
	for _, s := range []string{`"stan" → standard-ui`, "ui-bar", "globals.css"} {
		if !strings.Contains(x.Block, s) {
			t.Errorf("block lacks %q:\n%s", s, x.Block)
		}
	}
	// copies of one repo are one candidate, the active one first
	y := a.Assemble(ctx, Turn{Message: "atakangul.com"})
	if c := y.Refs[0].Candidates[0]; c.Entity != "project:atakangul" || len(c.Copies) != 1 {
		t.Errorf("copies not grouped: %+v", y.Refs)
	}
	for _, msg := range []string{"hey fuck you", "the lab is slow", "sure"} {
		if x := a.Assemble(ctx, Turn{Message: msg}); x.Block != "" {
			t.Errorf("%q loaded context:\n%s", msg, x.Block)
		}
	}
}

func TestEditDistance(t *testing.T) {
	for _, c := range []struct {
		a, b string
		d    int
	}{{"standart", "standard", 1}, {"stnadard", "standard", 1}, {"standart", "standardui", 3}, {"abc", "abc", 0}, {"kitten", "sitting", 3}} {
		if got := editDistance(c.a, c.b, 5); got != c.d {
			t.Errorf("%s/%s = %d want %d", c.a, c.b, got, c.d)
		}
	}
}

type evalCase struct {
	Msg         string   `json:"msg"`
	Focus       []string `json:"focus"`
	Expect      []string `json:"expect"`
	None        bool     `json:"none"`
	AmbiguousOK bool     `json:"ambiguous_ok"`
	Task        []string `json:"task"`
	Standards   []string `json:"standards"`
	NoStandards bool     `json:"no_standards"`
	Why         string   `json:"why"`
}

// TestContextEval scores the assembler on real messages against the real
// world index and memory (ORCHESTRATOR.md, "Measuring it"). It runs only on
// a machine with the projects; it prints the report and fails on a wrong
// confident resolution or a drop below the bars.
func TestContextEval(t *testing.T) {
	home, _ := os.UserHomeDir()
	if _, err := os.Stat(filepath.Join(home, "projects", "axon")); err != nil {
		t.Skip("no projects folder")
	}
	w, err := BuildWorld(settings.WorldSettings{}, settings.Settings{}.Session.Root())
	if err != nil {
		t.Fatal(err)
	}
	mem, _ := OpenMemory(realMemoryPath(), nil)
	a := &Assembler{World: w, Mem: mem}

	f, err := os.Open("../../testdata/context_eval.jsonl")
	if os.IsNotExist(err) {
		t.Skip("testdata/context_eval.jsonl is local only")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var cases []evalCase
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var c evalCase
		if err := json.Unmarshal(sc.Bytes(), &c); err != nil {
			t.Fatalf("bad case %s: %v", sc.Text(), err)
		}
		cases = append(cases, c)
	}
	id := func(s string) string { return "project:" + s }

	var need, found, wrong, noise, noneCases, noneClean, taskNeed, taskFound, stdNeed, stdFound, stdNoise, tokens int
	var took []time.Duration
	var report strings.Builder
	for _, c := range cases {
		var focus []string
		for _, f := range c.Focus {
			focus = append(focus, id(f))
		}
		x := a.Assemble(context.Background(), Turn{Message: c.Msg, Focus: focus})
		took = append(took, x.Took)
		tokens += len(x.Block) / 4
		var problems []string

		ok := map[string]bool{}
		for _, e := range c.Expect {
			need++
			hit := false
			for _, alt := range strings.Split(e, "|") {
				ok[id(alt)] = true
				for _, r := range x.Refs {
					for i, cd := range r.Candidates {
						if cd.Entity == id(alt) && (i == 0 || c.AmbiguousOK) && (r.Confident() || c.AmbiguousOK) {
							hit = true
						}
						if i == 0 && slices.Contains(cd.Copies, id(alt)) {
							hit = true
						}
					}
				}
			}
			if hit {
				found++
			} else {
				problems = append(problems, "missed "+e)
			}
		}
		for _, r := range x.Refs {
			top := r.Candidates[0]
			if ok[top.Entity] {
				continue
			}
			if r.Confident() {
				wrong++
				problems = append(problems, fmt.Sprintf("WRONG confident %q → %s", r.Mention, top.Entity))
			} else {
				noise++
				problems = append(problems, fmt.Sprintf("noise %q → %s", r.Mention, top.Entity))
			}
		}
		if c.None {
			noneCases++
			if len(x.Refs) == 0 {
				noneClean++
			}
		}
		for _, k := range c.Task {
			taskNeed++
			if slices.Contains(x.Task, k) {
				taskFound++
			} else {
				problems = append(problems, "task lacks "+k)
			}
		}
		for _, k := range c.Standards {
			stdNeed++
			got := false
			for _, r := range x.Standards {
				got = got || r.Key == k
			}
			if got {
				stdFound++
			} else {
				problems = append(problems, "standard missing "+k)
			}
		}
		if c.NoStandards && len(x.Standards) > 0 {
			stdNoise++
			problems = append(problems, fmt.Sprintf("standards loaded on %q", c.Msg))
		}
		mark := "ok  "
		if len(problems) > 0 {
			mark = "FAIL"
		}
		fmt.Fprintf(&report, "%s %-60.60q %s\n", mark, c.Msg, strings.Join(problems, "; "))
	}
	sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
	p := func(q float64) time.Duration { return took[int(q*float64(len(took)-1))] }
	pct := func(a, b int) float64 {
		if b == 0 {
			return 1
		}
		return float64(a) / float64(b)
	}
	fmt.Fprintf(&report, "\ncases %d · ref recall %.0f%% (%d/%d) · wrong-confident %d · noise refs %d · none-clean %.0f%% (%d/%d)\n",
		len(cases), 100*pct(found, need), found, need, wrong, noise, 100*pct(noneClean, noneCases), noneClean, noneCases)
	fmt.Fprintf(&report, "task recall %.0f%% · standards recall %.0f%% (%d/%d) · standards on chit-chat %d · avg block %d tokens · latency p50 %v p95 %v max %v\n",
		100*pct(taskFound, taskNeed), 100*pct(stdFound, stdNeed), stdFound, stdNeed, stdNoise, tokens/len(cases), p(0.5), p(0.95), took[len(took)-1])
	t.Log("\n" + report.String())
	os.WriteFile(filepath.Join(os.TempDir(), "axon-context-eval.txt"), []byte(report.String()), 0o644)

	if wrong > 0 {
		t.Errorf("%d wrong confident resolutions", wrong)
	}
	if pct(found, need) < 0.9 || pct(noneClean, noneCases) < 0.9 || stdNoise > 0 {
		t.Errorf("below the bar: recall %.2f none-clean %.2f standards-noise %d", pct(found, need), pct(noneClean, noneCases), stdNoise)
	}
	if p(0.95) > 50*time.Millisecond {
		t.Errorf("p95 latency %v over 50ms", p(0.95))
	}
}
