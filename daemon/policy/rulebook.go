package policy

import (
	"encoding/json"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// The rule book says what agents may do with their tools, in Claude Code's way
// of writing it, on ACP's kinds of tool: read, edit, delete, move, search,
// execute, fetch, other. A rule is a kind, or a kind with what it is about:
//
//	execute(go test *)     a command; * is anything
//	edit(./docs/**)        a file: ./ the project, ~/ your home, // this disk
//	fetch(domain:*.dev)    a website
//
// Never beats ask, and ask beats free, wherever they stand. A rule for one
// caller counts before the ones for everyone, except that never stays never.

// Call is one tool an agent wants to use.
type Call struct {
	Kind  string          `json:"kind"`
	Title string          `json:"title"`
	Input json.RawMessage `json:"input,omitempty"`
	Paths []string        `json:"paths,omitempty"`
	Cwd   string          `json:"cwd,omitempty"`
}

// target is one thing a call touches.
type target struct {
	text  string   // what a rule has to allow
	also  []string // other names of it, which only forbid
	clear bool     // text says all there is to it
}

// Judge finds what rules say about c, and for who. by is the rule that decided,
// empty when none speaks of this.
func (c Call) Judge(rules map[string]string, who string) (rule Rule, by string) {
	targets := c.targets()
	mine, all := map[string]string{}, map[string]string{}
	suffix := " for " + strings.ToLower(who)
	for key, rule := range rules {
		if name, ok := strings.CutSuffix(strings.ToLower(key), suffix); ok {
			mine[name] = rule
		} else if !strings.Contains(key, ") for ") {
			all[key] = rule
		}
	}
	if by := c.hit(all, Never, targets); by != "" {
		return Never, by
	}
	for _, set := range []map[string]string{mine, all} {
		for _, rule := range []Rule{Never, Ask} {
			if by := c.hit(set, rule, targets); by != "" {
				return rule, by
			}
		}
		if by := c.allFree(set, targets); by != "" {
			return Free, by
		}
	}
	return "", ""
}

// Quiet says c only looks, and only inside its project.
func (c Call) Quiet() bool {
	switch c.Kind {
	case "think":
		return true
	case "read", "search":
	default:
		return false
	}
	for _, t := range c.targets() {
		if !t.clear || !matchPath("./**", t.text, c.Cwd) {
			return false
		}
	}
	return c.Kind == "search" || len(c.files()) > 0
}

// Always is the rule a yes for good writes: this command or this kind of work
// in the project, and nothing wider.
func (c Call) Always() string {
	targets := c.targets()
	if len(targets) == 1 && targets[0].clear && !strings.Contains(targets[0].text, "*") {
		switch c.Kind {
		case "execute":
			return "execute(" + targets[0].text + ")"
		case "fetch":
			return "fetch(domain:" + targets[0].text + ")"
		case "read", "edit", "delete", "move", "search":
			return c.Kind + "(//" + strings.TrimPrefix(targets[0].text, "/") + ")"
		}
	}
	return ""
}

func (c Call) hit(rules map[string]string, want Rule, targets []target) string {
	for _, key := range sorted(rules) {
		if parseRule(rules[key]) != want {
			continue
		}
		for _, t := range targets {
			if slices.ContainsFunc(append([]string{t.text}, t.also...), func(s string) bool { return c.about(key, s) }) {
				return key
			}
		}
	}
	return ""
}

// allFree wants every part of the call allowed.
func (c Call) allFree(rules map[string]string, targets []target) (by string) {
	for _, t := range targets {
		by = ""
		for _, key := range sorted(rules) {
			if parseRule(rules[key]) == Free && (strings.EqualFold(key, c.Kind) || t.clear && c.about(key, t.text)) {
				by = key
				break
			}
		}
		if by == "" {
			return ""
		}
	}
	return by
}

func sorted(rules map[string]string) []string {
	keys := make([]string, 0, len(rules))
	for k := range rules {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// about says whether the rule called key speaks of text.
func (c Call) about(key, text string) bool {
	kind, what, narrow := strings.Cut(key, "(")
	if !strings.EqualFold(strings.TrimSpace(kind), c.Kind) {
		return false
	}
	if !narrow {
		return true
	}
	what = strings.TrimSuffix(what, ")")
	switch c.Kind {
	case "execute":
		if before, ok := strings.CutSuffix(what, " *"); ok && strings.EqualFold(before, text) {
			return true
		}
		return glob(what, text, ".*")
	case "fetch":
		return glob(strings.TrimPrefix(what, "domain:"), text, ".*")
	}
	return matchPath(what, text, c.Cwd)
}

func (c Call) targets() []target {
	var in struct {
		Command json.RawMessage `json:"command"`
		URL     string          `json:"url"`
	}
	_ = json.Unmarshal(c.Input, &in)
	switch c.Kind {
	case "execute":
		var line string
		if json.Unmarshal(in.Command, &line) != nil {
			var words []string
			_ = json.Unmarshal(in.Command, &words)
			for i, w := range words {
				if q, err := syntax.Quote(w, syntax.LangBash); err == nil {
					words[i] = q
				}
			}
			line = strings.Join(words, " ")
		}
		if line == "" {
			line = c.Title
		}
		return commands(line)
	case "fetch":
		u, err := url.Parse(in.URL)
		if err != nil || u.Hostname() == "" {
			return []target{{text: in.URL}}
		}
		return []target{{text: u.Hostname(), clear: true}}
	}
	var out []target
	for _, p := range c.files() {
		if !filepath.IsAbs(p) {
			p = filepath.Join(c.Cwd, p)
		}
		p = filepath.Clean(p)
		out = append(out, target{text: filepath.ToSlash(real(p)), also: []string{filepath.ToSlash(p)}, clear: true})
	}
	if out == nil { // it does not say where, so only a rule for the whole kind speaks
		out = []target{{clear: c.Kind == "search", text: filepath.ToSlash(real(c.Cwd)) + "/."}}
	}
	return out
}

func (c Call) files() []string {
	var in struct {
		Path, FilePath, Dest string
		Under                string `json:"file_path"`
	}
	_ = json.Unmarshal(c.Input, &in)
	files := slices.Clone(c.Paths)
	for _, p := range []string{in.Path, in.FilePath, in.Under} {
		if p != "" && !slices.Contains(files, p) {
			files = append(files, p)
		}
	}
	return files
}

// real is where p leads, also when its last part does not exist yet.
func real(p string) string {
	if to, err := filepath.EvalSymlinks(p); err == nil {
		return to
	}
	dir := filepath.Dir(p)
	if dir == p {
		return p
	}
	if _, err := os.Lstat(p); err == nil {
		return p // a link to nowhere
	}
	return filepath.Join(real(dir), filepath.Base(p))
}

// wrappers run the command that follows them.
var wrappers = []string{"sudo", "env", "xargs", "nohup", "time", "timeout", "nice", "command", "exec", "eval", "doas"}

var shells = []string{"sh", "bash", "zsh", "dash"}

// commands are the simple commands in a shell line, also the ones inside
// $( ), loops and functions.
func commands(line string) []target {
	file, err := syntax.NewParser().Parse(strings.NewReader(line), "")
	if err != nil {
		return []target{{text: line, also: strings.FieldsFunc(line, func(r rune) bool { return strings.ContainsRune(";&|\n", r) })}}
	}
	var out []target
	writes := false
	syntax.Walk(file, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Redirect:
			writes = writes || n.Op != syntax.RdrIn && n.Op != syntax.Hdoc && n.Op != syntax.DashHdoc && n.Op != syntax.WordHdoc &&
				n.Op != syntax.DplOut && n.Op != syntax.DplIn && (n.Word == nil || n.Word.Lit() != "/dev/null")
		case *syntax.CallExpr:
			if len(n.Args) > 0 {
				out = append(out, command(n)...)
			}
		}
		return true
	})
	if len(out) == 0 {
		return []target{{text: line}}
	}
	if writes { // what it writes, no rule about the command has seen
		for i := range out {
			out[i].clear = false
		}
	}
	return out
}

func command(call *syntax.CallExpr) []target {
	words := make([]string, len(call.Args))
	clear := len(call.Assigns) == 0
	for i, w := range call.Args {
		text, ok := literal(w)
		words[i], clear = text, clear && ok
	}
	t := target{text: strings.Join(words, " "), clear: clear}
	var inner []target
	for i, name := range words {
		name = strings.TrimSuffix(path.Base(filepath.ToSlash(name)), ".exe")
		t.also = append(t.also, strings.Join(append([]string{name}, words[i+1:]...), " "))
		if slices.Contains(shells, name) && i+2 < len(words) {
			for _, arg := range words[i+1:] {
				if !strings.HasPrefix(arg, "-") {
					inner = append(inner, commands(arg)...)
				}
			}
		}
		if i == 0 && !slices.Contains(wrappers, name) {
			break
		}
	}
	return append([]target{t}, inner...)
}

// literal is a word as the program gets it; ok is false when the shell fills
// something in first.
func literal(w *syntax.Word) (text string, ok bool) {
	var b strings.Builder
	ok = true
	var add func(parts []syntax.WordPart)
	add = func(parts []syntax.WordPart) {
		for _, p := range parts {
			switch p := p.(type) {
			case *syntax.Lit:
				b.WriteString(strings.ReplaceAll(p.Value, `\`, ""))
			case *syntax.SglQuoted:
				b.WriteString(p.Value)
			case *syntax.DblQuoted:
				add(p.Parts)
			default:
				ok = false
				_ = syntax.NewPrinter().Print(&b, p)
			}
		}
	}
	add(w.Parts)
	return b.String(), ok
}

// matchPath says whether the gitignore-like pattern covers file or a folder
// around it.
func matchPath(pattern, file, cwd string) bool {
	slash := func(p string) string { return strings.TrimSuffix(filepath.ToSlash(p), "/") }
	switch {
	case strings.HasPrefix(pattern, "//"):
		pattern = pattern[2:]
		if filepath.VolumeName(filepath.FromSlash(pattern)) == "" {
			pattern = "/" + pattern
		}
	case strings.HasPrefix(pattern, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			return false
		}
		pattern = slash(real(home)) + pattern[1:]
	case strings.HasPrefix(pattern, "./"):
		pattern = slash(real(cwd)) + pattern[1:]
	case !strings.Contains(pattern, "/"):
		pattern = "**/" + pattern
	default:
		pattern = slash(real(cwd)) + "/" + pattern
	}
	return glob(pattern, file, "[^/]*") || glob(pattern+"/**", file, "[^/]*")
}

// glob matches without regard to case, as Windows and macOS do. star is what
// one * stands for; ** is anything.
func glob(pattern, text, star string) bool {
	p := regexp.QuoteMeta(pattern)
	p = strings.ReplaceAll(p, `\*\*/`, "\x00")
	p = strings.ReplaceAll(p, `\*\*`, ".*")
	p = strings.ReplaceAll(p, `\*`, star)
	p = strings.ReplaceAll(p, "\x00", "(.*/)?")
	re, err := regexp.Compile("(?is)^" + p + "$")
	return err == nil && re.MatchString(text)
}
