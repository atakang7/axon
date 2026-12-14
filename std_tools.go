package axon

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
	"time"
)

// The tool set every coding model already knows: read_file, edit,
// write_file, bash, grep, glob, todo_write. Models are trained on this shape;
// an interface of our own (write modes, read modes, a goal tool, a checkpoint
// tool) is one more thing a small model gets wrong. See HARNESS.md and
// BEHAVIORS.md.
//
// The behaviour lives inside the tools, where no model can skip it:
//
//   - A file is edited only after it was read, and only while it is as it was
//     read. An edit is then an edit of text the model has seen, never of a
//     file it imagines.
//   - Every edit reports whether what it wrote still parses and builds.
//   - The shell keeps its directory and exports, like a terminal.

// fileLedger remembers which files the model has seen, as they were then.
type fileLedger struct {
	mu   sync.Mutex
	seen map[string]fileStamp
}

type fileStamp struct {
	size int64
	mod  time.Time
}

func stampOf(path string) (fileStamp, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return fileStamp{}, false
	}
	return fileStamp{size: info.Size(), mod: info.ModTime()}, true
}

// saw records path as the model now knows it.
func (l *fileLedger) saw(path string) {
	if l == nil {
		return
	}
	st, ok := stampOf(path)
	if !ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.seen == nil {
		l.seen = map[string]fileStamp{}
	}
	l.seen[filepath.Clean(path)] = st
}

// mayChange reports why the model may not change path yet, or "" when it
// may. A file that does not exist may always be created.
func (l *fileLedger) mayChange(path string) string {
	if l == nil {
		return ""
	}
	now, exists := stampOf(path)
	if !exists {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	before, ok := l.seen[filepath.Clean(path)]
	if !ok {
		return fmt.Sprintf("%s has not been read in this session. Read it with read_file first: an edit must be based on the file as it is.", path)
	}
	if before != now {
		return fmt.Sprintf("%s changed since you last read it. Read it again with read_file, then edit what is there now.", path)
	}
	return ""
}

// ledgerOf is the session's ledger; workspaces without one (tests) apply no
// read-before-edit rule.
func ledgerOf(ws Workspace) *fileLedger {
	if s, ok := ws.(*Session); ok {
		s.ledgerOnce.Do(func() { s.files = &fileLedger{} })
		return s.files
	}
	return nil
}

// ---------------------------------------------------------------------------
// read_file
// ---------------------------------------------------------------------------

const readFileDescription = `Read a file, with line numbers ("N<tab>text"). Reads up to 2000 lines from offset (1-based); pass offset and limit for a part of a long file. A directory returns its tree two levels deep.
Read every file you will edit before editing it. Read several files at once by making several read_file calls in one reply.`

// ReadFileTool reads a file or lists a directory.
func ReadFileTool(ws Workspace, lim Limits) Tool {
	return Tool{
		Name:        toolRead,
		Description: readFileDescription,
		Schema: obj("object", props{
			"path":   strSchema("File or directory, absolute or relative to the working directory."),
			"offset": intSchema("1-based line to start at. Optional."),
			"limit":  intSchema("Number of lines. Optional; default 2000."),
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
			ledgerOf(ws).saw(abs)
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
			l = l[:lineDisplayCap] + fmt.Sprintf("...[line truncated: %d bytes]", len(lines[i]))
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

const editDescription = `Replace exact text in a file. old_string must appear in the file exactly once (copy it from read_file output, without the line-number prefix, with enough surrounding lines to be unique), or set replace_all to replace every occurrence. The file must have been read first.
For several changes, make several edit calls in one reply. The result ends with a check of what was written (Go is formatted and built; JSON, Python and JavaScript are syntax-checked): "check: FAILED" means the edit broke something; fix that first.`

// EditTool replaces exact text in one file.
func EditTool(ws Workspace) Tool {
	return Tool{
		Name:        toolEdit,
		Description: editDescription,
		Schema: obj("object", props{
			"path":        strSchema("File to change."),
			"old_string":  strSchema("Exact text to replace."),
			"new_string":  strSchema("Replacement text."),
			"replace_all": boolSchema("Replace every occurrence. Default false."),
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
			ledger := ledgerOf(ws)
			if why := ledger.mayChange(abs); why != "" {
				return "", fmt.Errorf("%s", why)
			}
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
					text = strings.ReplaceAll(text, oldS, newS)
				} else {
					text = strings.Replace(text, oldS, newS, 1)
				}
				ws.RecordEdit(abs, raw0)
				if err := WriteFileAtomic(abs, []byte(joinEOL(text, crlf))); err != nil {
					return "", err
				}
				out := fmt.Sprintf("edited %s (%d replaced, line %d)", p.Path, count, line)
				if ctx.Value(deferCheckKey{}) != true {
					if check := afterWrite(ctx, []string{abs}); check != "" {
						out += "\n" + check
					}
				}
				ledger.saw(abs)
				return out, nil
			}
		},
	}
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

const writeFileDescription = `Write a whole file: create a new one, or replace an existing one completely. An existing file must have been read first. To change part of a file, use edit instead. The result ends with a check of what was written.`

// WriteFileTool creates or replaces a whole file.
func WriteFileTool(ws Workspace) Tool {
	var createdMu sync.Mutex
	created := map[string]bool{}
	return Tool{
		Name:        toolWrite,
		Description: writeFileDescription,
		Schema: obj("object", props{
			"path":    strSchema("File to write."),
			"content": strSchema("The file's full contents."),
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
			ledger := ledgerOf(ws)
			if why := ledger.mayChange(abs); why != "" {
				return "", fmt.Errorf("%s", why)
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
			ledger.saw(abs)
			return out, nil
		},
	}
}

// ---------------------------------------------------------------------------
// bash
// ---------------------------------------------------------------------------

const bashDescription = `Run a shell command and return its output and exit code. The shell keeps its working directory and exported variables between calls, like a terminal. Long output keeps its last lines plus any error lines from the part cut off. Do not pipe through | tail or | head; output is already trimmed.
A command still running after 10 s moves to the background on its own and you get a shell_id: wait for it with bash_output (20 s by default, wait_seconds up to 300), stop it with kill_shell. So run servers, builds and tests plainly; no &, nohup, sleep or timeout needed. Commands get no stdin: pass flags such as -y. Prefer read_file, grep and glob over cat, grep and find.`

// BashTool runs shell commands.
func BashTool(ws Workspace, shells *BackgroundShells, lim Limits) Tool {
	exec := ExecTool(ws, shells, lim)
	return Tool{
		Name:        toolExec,
		Description: bashDescription,
		Schema: obj("object", props{
			"command":           strSchema("The command."),
			"timeout":           intSchema("Optional. Seconds before it is stopped, if under 10; longer commands move to the background instead."),
			"run_in_background": boolSchema("Return at once with a shell_id instead of after up to 10 s. Default false."),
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

const grepDescription = `Search file contents with a regular expression (ripgrep syntax). Returns matching lines as path:line:text. Narrow with path (a directory or file) and glob (e.g. "*.go"). Use it to find definitions, callers and uses before reading.`

// GrepTool searches file contents.
func GrepTool(ws Workspace, lim Limits) Tool {
	search := SearchTool(ws, lim)
	return Tool{
		Name:        toolSearch,
		Description: grepDescription,
		Schema: obj("object", props{
			"pattern":          strSchema("Regular expression."),
			"path":             strSchema("Directory or file to search. Default: the working directory."),
			"glob":             strSchema("Only files matching this glob, e.g. \"*.go\" or \"src/**/*.ts\"."),
			"case_insensitive": boolSchema("Ignore case. Default false."),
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

const globDescription = `Find files by name pattern, e.g. "**/*.go" or "src/**/handler*.ts". Returns matching paths, relative to the search root, generated and tool directories left out.`

// maxGlobResults bounds one glob.
const maxGlobResults = 300

// GlobTool finds files by name.
func GlobTool(ws Workspace) Tool {
	return Tool{
		Name:        toolGlob,
		Description: globDescription,
		Schema: obj("object", props{
			"pattern": strSchema("Glob; ** matches any number of directories."),
			"path":    strSchema("Directory to search. Default: the working directory."),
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
			re, err := globRegexp(p.Pattern)
			if err != nil {
				return "", err
			}
			var out []string
			more := 0
			_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return nil
				}
				if d.IsDir() {
					if path != root && (skipDirs[d.Name()] || d.Name() == ".git") {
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
		case c == '{':
			b.WriteString("(?:")
		case c == '}':
			b.WriteString(")")
		case c == ',':
			b.WriteString("|")
		default:
			b.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// ---------------------------------------------------------------------------
// todo_write
// ---------------------------------------------------------------------------

const todoDescription = `Keep the plan for multi-step work: the whole list each time, each item pending, in_progress or completed, exactly one in_progress while working. Write it before the first change of a multi-step task and update it as items finish. Skip it for single-step work.`

// Todo is one item of the plan.
type Todo struct {
	Content string `json:"content"`
	Status  string `json:"status"`
}

// TodoTool keeps the session's plan.
func TodoTool(s *Session) Tool {
	return Tool{
		Name:        toolTask,
		Description: todoDescription,
		Schema: obj("object", props{
			"todos": arr(obj("object", props{
				"content": strSchema("The step, as a short imperative."),
				"status":  enumSchema("pending | in_progress | completed.", "pending", "in_progress", "completed"),
			}, []string{"content", "status"})),
		}, []string{"todos"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p struct {
				Todos []Todo `json:"todos"`
			}
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			active := 0
			for i, t := range p.Todos {
				if strings.TrimSpace(t.Content) == "" {
					return "", fmt.Errorf("todo %d: content is empty", i+1)
				}
				switch t.Status {
				case "pending", "completed":
				case "in_progress":
					active++
				default:
					return "", fmt.Errorf("todo %d: status must be pending, in_progress or completed", i+1)
				}
			}
			if active > 1 {
				return "", fmt.Errorf("%d items are in_progress; keep exactly one", active)
			}
			s.Todos = p.Todos
			return "plan updated\n" + s.todoLines(), s.Save()
		},
	}
}

func (s *Session) todoLines() string {
	var b strings.Builder
	for _, t := range s.Todos {
		mark := "[ ]"
		switch t.Status {
		case "completed":
			mark = "[x]"
		case "in_progress":
			mark = "[>]"
		}
		b.WriteString(mark + " " + t.Content + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}
