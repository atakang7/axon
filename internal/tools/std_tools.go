package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// The tool set every coding model already knows: read_file, edit,
// write_file, bash, grep, glob. Models are trained on this shape;
// an interface of our own (write modes, read modes, a goal tool, a checkpoint
// tool) is one more thing a small model gets wrong. See HARNESS.md and
// BEHAVIORS.md.
//
// The behaviour lives inside the tools, where no model can skip it:
//
//   - An edit names the exact text it replaces, so it changes text that is
//     there, never a file the model imagines.
//   - Every edit reports whether what it wrote still parses and builds.
//   - The shell keeps its directory and exports, like a terminal.

// ---------------------------------------------------------------------------
// read_file
// ---------------------------------------------------------------------------

const readFileDescription = `read_file(path, offset?, limit?) → numbered lines; a dir → its tree`

// ReadFileTool reads a file or lists a directory.
func ReadFileTool(ws Workspace, lim Limits) Tool {
	return Tool{
		Name:        Read,
		Description: readFileDescription,
		Schema: ObjectSchema("object", Props{
			"path":   StringSchema("File or directory, absolute or relative to the working directory."),
			"offset": IntSchema("1-based line to start at. Optional."),
			"limit":  IntSchema("Number of lines. Optional; default 2000."),
		}, []string{"path"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				Path   string `json:"path"`
				Offset int    `json:"offset"`
				Limit  int    `json:"limit"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Path) == "" {
				return "", fmt.Errorf("path is required")
			}
			abs := ws.ResolvePath(p.Path)
			info, err := os.Stat(abs)
			if err != nil {
				return "", err
			}
			if info.IsDir() {
				return dirTree(abs)
			}
			if msg, binary := binaryFileRefusal(abs); binary {
				return msg, nil
			}
			if p.Offset < 1 {
				p.Offset = 1
			}
			if p.Limit <= 0 {
				p.Limit = 2000
			}
			out, last, total, err := readLineRange(abs, p.Offset, p.Limit, readFileMaxBytes)
			if err != nil {
				return "", err
			}
			switch {
			case total == 0:
				return "[empty file]", nil
			case last < p.Offset:
				return fmt.Sprintf("[offset %d is past the end: the file has %d lines]", p.Offset, total), nil
			case last < total:
				out += fmt.Sprintf("\n[lines %d-%d of %d; read on with offset %d]", p.Offset, last, total, last+1)
			}
			return out, nil
		},
	}
}

// readFileMaxBytes bounds one read_file result whatever limit was asked, so a
// large limit cannot flood the context; the footer says where to read on.
const readFileMaxBytes = 100 << 10

// readLineRange returns lines offset.. (1-based) numbered "N\ttext", at most
// limit lines and about maxBytes, plus the last line returned and the file's
// line count. A final newline does not start another line, and a carriage
// return before it is not shown.
func readLineRange(abs string, offset, limit, maxBytes int) (string, int, int, error) {
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", 0, 0, err
	}
	text := strings.TrimSuffix(string(data), "\n")
	if text == "" {
		return "", 0, 0, nil
	}
	lines := strings.Split(text, "\n")
	const lineDisplayCap = 8192
	var b strings.Builder
	last := offset - 1
	for i := offset - 1; i < len(lines) && i < offset-1+limit; i++ {
		l := strings.TrimSuffix(lines[i], "\r")
		if len(l) > lineDisplayCap {
			l = strings.ToValidUTF8(l[:lineDisplayCap], "") + fmt.Sprintf("...[line truncated: %d bytes]", len(lines[i]))
		}
		if b.Len() > 0 && b.Len()+len(l) > maxBytes {
			break
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "%d\t%s", i+1, l)
		last = i + 1
	}
	return b.String(), last, len(lines), nil
}

// ---------------------------------------------------------------------------
// edit and write_file
// ---------------------------------------------------------------------------

const editDescription = `edit(path, old_string, new_string, replace_all?) → syntax/build check`

// EditTool replaces exact text in one file.
func EditTool(ws Workspace) Tool {
	return Tool{
		Name:        Edit,
		Description: editDescription,
		Schema: ObjectSchema("object", Props{
			"path":        StringSchema("File to change."),
			"old_string":  StringSchema("Exact text to replace."),
			"new_string":  StringSchema("Replacement text."),
			"replace_all": BoolSchema("Replace every occurrence. Default false."),
		}, []string{"path", "old_string", "new_string"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				Path       string `json:"path"`
				OldString  string `json:"old_string"`
				NewString  string `json:"new_string"`
				ReplaceAll bool   `json:"replace_all"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Path) == "" {
				return "", fmt.Errorf("path is required")
			}
			abs := ws.ResolvePath(p.Path)
			if info, err := os.Stat(abs); err != nil {
				return "", fmt.Errorf("%s does not exist; create it with write_file", p.Path)
			} else if info.IsDir() {
				return "", fmt.Errorf("%s is a directory, not a file", p.Path)
			}
			out, err := func() (string, error) {
				changing.Lock()
				defer changing.Unlock()
				data, err := os.ReadFile(abs)
				if err != nil {
					return "", err
				}
				raw0 := string(data)
				text, crlf := splitEOL(raw0)
				oldS, _ := splitEOL(p.OldString)
				newS, _ := splitEOL(p.NewString)
				switch n := strings.Count(text, oldS); {
				case oldS == "":
					return "", fmt.Errorf("old_string is empty; to create or replace a whole file use write_file")
				case oldS == newS:
					return "", fmt.Errorf("old_string and new_string are identical: nothing would change")
				case n == 0:
					return "", fmt.Errorf("old_string was not found in %s. Copy it exactly from read_file output (without the line-number prefix), including whitespace%s", p.Path, nearMatchHint(text, oldS))
				case n > 1 && !p.ReplaceAll:
					return "", fmt.Errorf("old_string appears %d times in %s (%s). Add surrounding lines to make it unique, or set replace_all", n, p.Path, matchLineSummary(text, oldS))
				default:
					count := 1
					line := strings.Count(text[:strings.Index(text, oldS)], "\n") + 1
					if p.ReplaceAll {
						count = n
					}
					ws.RecordEdit(abs, raw0)
					if err := WriteFileAtomic(abs, []byte(replaceKeepingEOL(raw0, text, oldS, joinEOL(newS, crlf), count))); err != nil {
						return "", err
					}
					out := fmt.Sprintf("edited %s (%d replaced, line %d)", p.Path, count, line)
					return out, nil
				}
			}()
			if err == nil && ctx.Value(deferCheckKey{}) != true {
				if check := afterWrite(ctx, []string{abs}); check != "" {
					out += "\n" + check
				}
			}
			return out, err
		},
	}
}

// changing is held from reading a file to having written it: tools are called
// side by side, by helpers too, and the later write would drop the earlier one.
var changing sync.Mutex

// replaceKeepingEOL replaces the first n places of old, given as found in text
// (raw with LF line endings), and leaves every other byte of raw alone: a file
// with mixed line endings must not change on lines nobody named.
func replaceKeepingEOL(raw, text, old, repl string, n int) string {
	if len(raw) == len(text) {
		return strings.Replace(raw, old, repl, n)
	}
	var b strings.Builder
	r, t := 0, 0               // the same place in raw and in text
	skip := func(to int) int { // moves both on to text[to]
		for ; t < to; t++ {
			if text[t] == '\n' && raw[r] == '\r' {
				r++
			}
			r++
		}
		return r
	}
	for ; n > 0; n-- {
		at := t + strings.Index(text[t:], old)
		from := r
		b.WriteString(raw[from:skip(at)])
		b.WriteString(repl)
		skip(at + len(old))
	}
	b.WriteString(raw[r:])
	return b.String()
}

// nearMatchHint finds old in text ignoring each line's leading and trailing
// whitespace (tabs versus spaces, trailing blanks) and shows the file's real
// lines there, so the next edit can copy them exactly. "" when there is none.
func nearMatchHint(text, old string) string {
	want := strings.Split(strings.Trim(old, "\n"), "\n")
	for i := range want {
		want[i] = strings.TrimSpace(want[i])
	}
	lines := strings.Split(text, "\n")
	for i := 0; i+len(want) <= len(lines); i++ {
		ok := true
		for j, w := range want {
			if strings.TrimSpace(lines[i+j]) != w {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		got := lines[i : i+len(want)]
		if len(got) > 8 {
			got = got[:8]
		}
		return fmt.Sprintf(".\nIt matches line %d if whitespace is ignored; the file has there (one quoted string per line): %s", i+1, quoteLines(got))
	}
	return ""
}

func quoteLines(ls []string) string {
	q := make([]string, len(ls))
	for i, l := range ls {
		q[i] = fmt.Sprintf("%q", l)
	}
	return strings.Join(q, " ")
}

const writeFileDescription = `write_file(path, content) → syntax/build check`

// WriteFileTool creates or replaces a whole file.
func WriteFileTool(ws Workspace) Tool {
	var createdMu sync.Mutex
	created := map[string]bool{}
	return Tool{
		Name:        Write,
		Description: writeFileDescription,
		Schema: ObjectSchema("object", Props{
			"path":    StringSchema("File to write."),
			"content": StringSchema("The file's full contents."),
		}, []string{"path", "content"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				Path    string  `json:"path"`
				Content *string `json:"content"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Path) == "" || p.Content == nil {
				return "", fmt.Errorf("path and content are required")
			}
			abs := ws.ResolvePath(p.Path)
			if info, err := os.Stat(abs); err == nil && info.IsDir() {
				return "", fmt.Errorf("%s is a directory, not a file", p.Path)
			}
			createdMu.Lock()
			wasCreated := created[abs]
			createdMu.Unlock()
			out, err := writeSaveModeOpts(ws, abs, *p.Content, ctx.Value(allowShrinkKey{}) == true || wasCreated)
			if err != nil {
				return "", err
			}
			if strings.HasSuffix(out, "(created)") {
				createdMu.Lock()
				created[abs] = true
				createdMu.Unlock()
			}
			if ctx.Value(deferCheckKey{}) != true {
				if check := afterWrite(ctx, []string{abs}); check != "" {
					out += "\n" + check
				}
			}
			return out, nil
		},
	}
}

// ---------------------------------------------------------------------------
// bash
// ---------------------------------------------------------------------------

const bashDescription = `bash(command) → output, exit code; >10 s → shell_id`

// BashTool runs shell commands.
func BashTool(ws Workspace, shells *BackgroundShells, lim Limits) Tool {
	exec := ExecTool(ws, shells, lim)
	return Tool{
		Name:        Exec,
		Description: bashDescription,
		Schema: ObjectSchema("object", Props{
			"command":           StringSchema("The command."),
			"timeout":           IntSchema("Optional. Seconds before it is stopped, if under 10; longer commands move to the background instead."),
			"run_in_background": BoolSchema("Return at once with a shell_id instead of after up to 10 s. Default false."),
		}, []string{"command"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				Command         string `json:"command"`
				Timeout         int    `json:"timeout"`
				TimeoutSeconds  int    `json:"timeout_seconds"`
				RunInBackground bool   `json:"run_in_background"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			if p.Timeout == 0 && p.TimeoutSeconds > 0 {
				p.Timeout = p.TimeoutSeconds
			}
			inner, _ := json.Marshal(map[string]any{"command": p.Command, "timeout_seconds": p.Timeout, "run_in_background": p.RunInBackground})
			return exec.Fn(ctx, inner)
		},
	}
}

// ---------------------------------------------------------------------------
// grep and glob
// ---------------------------------------------------------------------------

const grepDescription = `grep(pattern, path?, glob?) → path:line:text`

// GrepTool searches file contents.
func GrepTool(ws Workspace, lim Limits) Tool {
	search := SearchTool(ws, lim)
	return Tool{
		Name:        Search,
		Description: grepDescription,
		Schema: ObjectSchema("object", Props{
			"pattern":          StringSchema("Regular expression."),
			"path":             StringSchema("Directory or file to search. Default: the working directory."),
			"glob":             StringSchema("Only files matching this glob, e.g. \"*.go\" or \"src/**/*.ts\"."),
			"case_insensitive": BoolSchema("Ignore case. Default false."),
		}, []string{"pattern"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				Pattern         string `json:"pattern"`
				Path            string `json:"path"`
				Glob            string `json:"glob"`
				CaseInsensitive bool   `json:"case_insensitive"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			in := map[string]any{"query": p.Pattern, "mode": searchRegex, "path": p.Path, "case_sensitive": !p.CaseInsensitive}
			if p.Glob != "" {
				in["globs"] = []string{p.Glob}
			}
			inner, _ := json.Marshal(in)
			return search.Fn(ctx, inner)
		},
	}
}

const globDescription = `glob(pattern) → paths`

// maxGlobResults bounds one glob.
const maxGlobResults = 300

// GlobTool finds files by name.
func GlobTool(ws Workspace) Tool {
	return Tool{
		Name:        Glob,
		Description: globDescription,
		Schema: ObjectSchema("object", Props{
			"pattern": StringSchema("Glob; ** matches any number of directories."),
			"path":    StringSchema("Directory to search. Default: the working directory."),
		}, []string{"pattern"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				Pattern string `json:"pattern"`
				Path    string `json:"path"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			root := ws.Dir()
			if strings.TrimSpace(p.Path) != "" {
				root = ws.ResolvePath(p.Path)
			}
			if _, err := os.Stat(root); err != nil {
				return "", err // no such folder is not the same as no such file in it
			}
			re, err := globRegexp(p.Pattern)
			if err != nil {
				return "", err
			}
			var out []string
			more := 0
			err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if err != nil {
					return nil
				}
				if d.IsDir() {
					if path != root && (SkipDirs[d.Name()] || d.Name() == ".git") {
						return filepath.SkipDir
					}
					return nil
				}
				rel, _ := filepath.Rel(root, path)
				rel = filepath.ToSlash(rel)
				if re.MatchString(rel) {
					if len(out) < maxGlobResults {
						out = append(out, rel)
					} else {
						more++
					}
				}
				return nil
			})
			if err != nil {
				return "", err
			}
			if len(out) == 0 {
				return "[no files match " + p.Pattern + "]", nil
			}
			sort.Strings(out)
			res := strings.Join(out, "\n")
			if more > 0 {
				res += fmt.Sprintf("\n[%d more; narrow the pattern]", more)
			}
			return res, nil
		},
	}
}

// globRegexp compiles a glob with ** into a regular expression over
// slash-separated relative paths. A pattern without a slash matches the base
// name anywhere, as most tools do.
func globRegexp(pattern string) (*regexp.Regexp, error) {
	pattern = filepath.ToSlash(strings.TrimSpace(pattern))
	if pattern == "" {
		return nil, fmt.Errorf("pattern is required")
	}
	if !strings.Contains(pattern, "/") {
		pattern = "**/" + pattern
	}
	var b strings.Builder
	b.WriteString("^")
	open := 0 // the {a,b} choices we are inside of
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			b.WriteString(".*")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '[' && letterClass.MatchString(pattern[i:]):
			class := letterClass.FindString(pattern[i:])
			i += len(class) - 1
			inside := class[1 : len(class)-1]
			b.WriteByte('[')
			if inside[0] == '!' || inside[0] == '^' {
				b.WriteString("^/")
				inside = inside[1:]
			}
			b.WriteString(classEscapes.Replace(inside) + "]")
		case c == '{' && strings.Count(pattern[i:], "}") > open:
			b.WriteString("(?:")
			open++
		case c == '}' && open > 0:
			b.WriteString(")")
			open--
		case c == ',' && open > 0:
			b.WriteString("|")
		default:
			b.WriteString(regexp.QuoteMeta(pattern[i : i+1]))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// letterClass is a glob's [abc], [a-z] or [!a-z].
var (
	letterClass  = regexp.MustCompile(`^\[[!^]?[^\]/]+\]`)
	classEscapes = strings.NewReplacer("[", `\[`, `\`, `\\`, "^", `\^`)
)
