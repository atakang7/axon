package axon

import "testing"

func TestBrotherStopEndsReviews(t *testing.T) {
	b := newRunBuilder(t)
	b.user("build the Orbit page")
	a := &Agent{session: b.s}
	b.s.Append(Msg{Role: "tool", ToolName: "brother", Content: "# Frontier Council — 1/1\n\n## ChatGPT Web (Sol)\nNOT YET — fix the RPM, then STOP and ship."})
	if a.stopBlock("council") != "" {
		t.Fatal("NOT YET ... then STOP is a fix, not a stop")
	}
	b.s.Append(Msg{Role: "tool", ToolName: "brother", Content: "# Frontier Council — 1/1\n\n## ChatGPT Web (Sol)\nYES. STOP — Orbit is complete."})
	for _, n := range []string{"council", "brother", "edit", "screenshot"} {
		if a.stopBlock(n) == "" {
			t.Fatalf("%s allowed after brother STOP", n)
		}
	}
	if a.stopBlock("read_file") != "" {
		t.Fatal("reads stay allowed")
	}
	b.user("now add a dark mode")
	if a.stopBlock("edit") != "" {
		t.Fatal("a new request reopens work")
	}
}
