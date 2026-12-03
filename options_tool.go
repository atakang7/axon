package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Planning by picking, not by defining. On a new, unclear goal the agent shows
// the user 2–4 concrete options (a mockup, a text sample, a behavior demo),
// the user picks or revises, and the pick is locked. Once a goal is locked the
// option tool refuses, so the agent can only execute. Every pick also lands in
// a preferences file that is shown to the agent the next time it makes
// options, so later rounds already lean the user's way.

const (
	toolShowOptions   = "show_options"
	toolLockDirection = "lock_direction"
)

func lockPath(ws Workspace) string { return filepath.Join(ws.Dir(), ".axon", "lock.md") }

func prefsPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "cortex", "prefs.md")
}

func goalKey(goal string) string {
	return strings.ToLower(strings.Join(strings.Fields(goal), " "))
}

// lockedGoal returns the locked spec for goal, if any.
func lockedGoal(ws Workspace, goal string) (string, bool) {
	b, err := os.ReadFile(lockPath(ws))
	if err != nil {
		return "", false
	}
	key := goalKey(goal)
	for _, sec := range strings.Split(string(b), "\n## ")[1:] {
		head, body, _ := strings.Cut(sec, "\n")
		if goalKey(head) == key {
			return strings.TrimSpace(body), true
		}
	}
	return "", false
}

// recentPrefs returns the newest pick lines, so options lean toward them.
func recentPrefs(n int) string {
	p := prefsPath()
	if p == "" {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

type option struct {
	Title       string `json:"title"`
	Why         string `json:"why"`
	Preview     string `json:"preview"`
	Recommended bool   `json:"recommended"`
}

// ShowOptionsTool renders options as a page and tells the agent to stop and wait.
func ShowOptionsTool(ws Workspace) Tool {
	desc := "Plan by showing, not asking. Use ONLY when a NEW goal's direction is unclear (look, format, behavior). " +
		"Never ask the user to define things in words and never ask about small things: decide those yourself. " +
		"Give 2-4 options that are truly different directions, each with a SHORT concrete preview the user can judge at a glance: " +
		"a few lines of the actual text/format, a 3-5 step behavior demo, or a known reference (\"looks like Hollow Knight: hand-drawn, muted, side view\"). " +
		"Max 600 characters per preview. No drawn mockups, no SVG, no full pages. Decide fast and write the options straight into this call; never draft or iterate them in your thinking. " +
		"Mark exactly one recommended. After this call, end your turn: the user answers with a letter or a revision. " +
		"On a revision, call again with options narrowed around what they picked. When they accept one, call " + toolLockDirection + " and execute with no more questions. " +
		"Refused for a goal that is already locked."
	if p := recentPrefs(12); p != "" {
		desc += "\n\nThe user's recent picks (lean toward these):\n" + p
	}
	return Tool{Name: toolShowOptions, Description: desc, Schema: obj("object", props{
		"goal":     strSchema("The goal these options are for, a short stable name (reuse it on revisions and in lock_direction)"),
		"question": strSchema("One short line: what the user is choosing"),
		"options": arr(obj("object", props{
			"title":       strSchema("2-5 words"),
			"why":         strSchema("One line: what this direction is and why it may fit"),
			"preview":     strSchema("Short concrete sample, max 600 chars: text sample, behavior demo, or a known reference"),
			"recommended": boolSchema("true on exactly one option"),
		}, []string{"title", "why", "preview"})),
	}, []string{"goal", "question", "options"}), Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
		var a struct {
			Goal     string   `json:"goal"`
			Question string   `json:"question"`
			Options  []option `json:"options"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", err
		}
		if strings.TrimSpace(a.Goal) == "" {
			return "", fmt.Errorf("show_options: goal is required")
		}
		if spec, ok := lockedGoal(ws, a.Goal); ok {
			return "", fmt.Errorf("show_options: %q is locked, no more questions. Execute this spec:\n%s", a.Goal, spec)
		}
		if n := len(a.Options); n < 2 || n > 4 {
			return "", fmt.Errorf("show_options: give 2-4 options, got %d", n)
		}
		seen := map[string]int{}
		rec := 0
		for i, o := range a.Options {
			if strings.TrimSpace(o.Preview) == "" {
				return "", fmt.Errorf("show_options: option %d has no preview; every option needs a concrete sample", i+1)
			}
			if n := len(o.Preview); n > 600 {
				return "", fmt.Errorf("show_options: option %d preview is %d chars; max 600. Use a few lines or a known reference, not a mockup", i+1, n)
			}
			k := strings.Join(strings.Fields(strings.ToLower(o.Preview)), " ")
			if j, dup := seen[k]; dup {
				return "", fmt.Errorf("show_options: options %d and %d have the same preview; make them truly different directions", j+1, i+1)
			}
			seen[k] = i
			if o.Recommended {
				rec++
			}
		}
		if rec != 1 {
			return "", fmt.Errorf("show_options: mark exactly one option recommended, got %d", rec)
		}

		page, err := writeOptionsPage(ws, a.Goal, a.Question, a.Options)
		if err != nil {
			return "", err
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s\n", a.Question)
		for i, o := range a.Options {
			tag := ""
			if o.Recommended {
				tag = " (recommended)"
			}
			fmt.Fprintf(&b, "\n%c) %s%s: %s", 'A'+i, o.Title, tag, o.Why)
		}
		fmt.Fprintf(&b, "\n\nPreviews: %s", page)
		b.WriteString("\n\nShown to the user. END YOUR TURN NOW: repeat the lettered list above as your reply, nothing else. The user answers with a letter or a revision.")
		return b.String(), nil
	}}
}

func writeOptionsPage(ws Workspace, goal, question string, opts []option) (string, error) {
	dir := filepath.Join(ws.Dir(), ".axon", "options")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Options</title><style>
body{font:15px system-ui,sans-serif;margin:0;padding:24px;background:#f5f4f1;color:#1d1d1b}
h1{font-size:20px;margin:0 0 4px}p.q{margin:0 0 20px;color:#555}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(320px,1fr));gap:16px}
.card{background:#fff;border-radius:12px;padding:16px;box-shadow:0 1px 3px #0002}
.card.rec{outline:2px solid #2f6fed}.tag{font-size:12px;color:#2f6fed;font-weight:600}
h2{font-size:17px;margin:0 0 4px}.why{color:#555;margin:0 0 12px}
iframe{width:100%;height:360px;border:1px solid #ddd;border-radius:8px;background:#fff}
pre{white-space:pre-wrap;background:#f7f7f5;border:1px solid #e5e5e0;border-radius:8px;padding:12px;margin:0;max-height:360px;overflow:auto}
@media(prefers-color-scheme:dark){body{background:#161615;color:#eee}.card{background:#222}.why,p.q{color:#aaa}pre{background:#1b1b1a;border-color:#333}}
</style>`)
	fmt.Fprintf(&b, "<h1>%s</h1><p class=q>%s</p><div class=grid>", html.EscapeString(goal), html.EscapeString(question))
	for i, o := range opts {
		cls, tag := "card", ""
		if o.Recommended {
			cls, tag = "card rec", "<div class=tag>RECOMMENDED</div>"
		}
		fmt.Fprintf(&b, "<div class=%q>%s<h2>%c) %s</h2><p class=why>%s</p>", cls, tag, 'A'+i, html.EscapeString(o.Title), html.EscapeString(o.Why))
		if strings.HasPrefix(strings.TrimSpace(o.Preview), "<") {
			fmt.Fprintf(&b, "<iframe sandbox=\"allow-scripts\" srcdoc=\"%s\"></iframe>", html.EscapeString(o.Preview))
		} else {
			fmt.Fprintf(&b, "<pre>%s</pre>", html.EscapeString(o.Preview))
		}
		b.WriteString("</div>")
	}
	b.WriteString("</div>")
	p := filepath.Join(dir, time.Now().Format("20060102-150405")+".html")
	return p, os.WriteFile(p, []byte(b.String()), 0o644)
}

// LockDirectionTool records the user's pick as the goal's spec and learns from it.
func LockDirectionTool(ws Workspace) Tool {
	return Tool{Name: toolLockDirection, Description: "Lock the direction the user picked in " + toolShowOptions + ". After this, execute the spec to the end with no more questions; show_options is refused for this goal.", Schema: obj("object", props{
		"goal":   strSchema("Same goal name used in show_options"),
		"choice": strSchema("What the user picked, in their words (e.g. 'B, but warmer colors')"),
		"spec":   strSchema("The exact output to build: what it looks like / says / does, concrete enough to check the result against"),
		"taste":  strSchema("One line: what this pick says about the user's taste, reusable for future options"),
	}, []string{"goal", "choice", "spec"}), Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
		var a struct{ Goal, Choice, Spec, Taste string }
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", err
		}
		if strings.TrimSpace(a.Goal) == "" || strings.TrimSpace(a.Spec) == "" {
			return "", fmt.Errorf("lock_direction: goal and spec are required")
		}
		if _, ok := lockedGoal(ws, a.Goal); ok {
			return "", fmt.Errorf("lock_direction: %q is already locked; execute it", a.Goal)
		}
		lp := lockPath(ws)
		if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
			return "", err
		}
		f, err := os.OpenFile(lp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(f, "\n## %s\nPicked: %s\n%s\n", strings.TrimSpace(a.Goal), strings.TrimSpace(a.Choice), strings.TrimSpace(a.Spec))
		f.Close()

		if pp := prefsPath(); pp != "" {
			line := strings.TrimSpace(a.Taste)
			if line == "" {
				line = strings.TrimSpace(a.Choice)
			}
			_ = os.MkdirAll(filepath.Dir(pp), 0o755)
			if pf, err := os.OpenFile(pp, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
				fmt.Fprintf(pf, "- %s (%s, %s)\n", line, strings.TrimSpace(a.Goal), time.Now().Format("2006-01-02"))
				pf.Close()
			}
		}
		return "Locked " + lp + ". Execute the spec now, to the end. No more questions on this goal: decide anything small yourself and check the result against the spec.", nil
	}}
}
