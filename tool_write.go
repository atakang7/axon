package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ---------------------------------------------------------------------------
// WRITE
// ---------------------------------------------------------------------------

// writeDescription is the model's only guidance on how to change a file, so
// the mode ordering here is the mode ranking the model adopts.
//
// It used to lead with save and told the model to use it "whenever you have
// the whole file in hand". Since a file is almost always changed right after
// being read, that condition is nearly always true, and traced runs showed
// the consequence: five consecutive full-file rewrites for a change touching
// a few lines each, re-emitting every unchanged line as output tokens. The
// targeted modes were never chosen once.
//
// Ordering now runs narrowest-first and names the condition for save in terms
// of the edit rather than the model's context.
const writeDescription = `Write to a file. Choose the mode by the size of the change, not by how much of the file you happen to have in hand.
  - replace_string: replace one exact occurrence of old_str. This is the normal way to change a file that already exists. Include enough surrounding context in old_str for the match to be unique.
  - replace_lines: replace lines [start_line, end_line]. Use when the text is long or awkward to quote exactly. Take the numbers from a fresh read of the file, not from memory, and include every line you intend to replace — a range that stops one line short silently deletes whatever closed the block.
  - insert_at_line: insert before start_line (1-based). Use to add without disturbing what is already there.
  - save: set the file's full contents. Correct for a new file, or when genuinely replacing nearly all of an existing one.
  - edits: several exact replacements in one call, in one file or many: [{path, old_str, content}, ...] (path defaults to the top-level path; mode is not needed). All of them apply or none do. Use it whenever a change has more than one hunk: one call instead of one per hunk.

Having just read a file is not a reason to rewrite it. A full rewrite costs output in proportion to the file's size instead of the change's, and it silently drops anything you did not carry over.

Writes are atomic (tmp + rename) and each one is recorded so it can be reverted. Write code indented as it should stay. After a write the result reports a check of what was written: Go is gofmt'ed and its package built, JSON parsed, Python compiled, JavaScript syntax-checked. "check: FAILED" means the edit broke something: fix it before anything else.`

type writeInput struct {
	Edits     []writeEdit `json:"edits"`
	Path      string      `json:"path"`
	Mode      string      `json:"mode"`
	Content   string      `json:"content"`
	OldStr    string      `json:"old_str"`
	StartLine int         `json:"start_line"`
	EndLine   int         `json:"end_line"`
}

func parseAndValidateWriteInput(raw json.RawMessage, ws Workspace) (*writeInput, string, error) {
	var p writeInput
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, "", err
	}

	// content is in the schema's required list, but nothing enforces that
	// before the call arrives, and an absent key unmarshals to "" — which is
	// indistinguishable from a deliberate deletion. A traced run dropped a
	// line of source that way and spent two calls putting it back. Absent is
	// a malformed call; empty is a deletion the caller has to ask for.
	var supplied map[string]json.RawMessage
	if err := json.Unmarshal(raw, &supplied); err != nil {
		return nil, "", err
	}

	if len(p.Edits) > 0 {
		return &p, "", nil
	}
	if strings.TrimSpace(p.Path) == "" {
		return nil, "", fmt.Errorf("path is required")
	}

	abs := ws.ResolvePath(p.Path)

	switch p.Mode {
	case writeSave:
		// no extra validation needed
	case writeReplaceStr:
		if p.OldStr == "" {
			// The mode named here must be one that exists. It read
			// "use overwrite" for a while — there is no overwrite mode, and
			// a caller following the advice gets a second, equally opaque
			// error out of the default branch below.
			return nil, "", fmt.Errorf("old_str is required for mode=replace_string (use mode=save if you mean to replace the whole file)")
		}
		if _, ok := supplied["content"]; !ok {
			return nil, "", fmt.Errorf("content is required for mode=replace_string — send the replacement text, or content:\"\" if you really mean to delete the matched text")
		}
	case writeReplaceLn:
		if p.StartLine < 1 || p.EndLine < p.StartLine {
			return nil, "", fmt.Errorf("start_line >= 1 and end_line >= start_line are required for mode=replace_lines")
		}
	case writeInsertAt:
		if p.StartLine < 1 {
			return nil, "", fmt.Errorf("start_line >= 1 is required for mode=insert_at_line")
		}
	default:
		return nil, "", fmt.Errorf("mode is required: save | replace_string | replace_lines | insert_at_line")
	}
	return &p, abs, nil
}

func WriteTool(ws Workspace) Tool {
	return Tool{
		Name:        toolWrite,
		Description: writeDescription,
		Schema: obj("object", props{
			"path": strSchema("Relative or absolute file path."),
			// Order matters here, and it is the reason this line reads oddly
			// against the constant block above. The enum led with save, and
			// so did its description; traced runs showed the model picking
			// save every single time, even after the prose in
			// writeDescription was rewritten to argue against it. The
			// structured schema is the stronger signal, so the narrow modes
			// go first and save goes last, with the condition for each
			// stated where the model reads the field.
			"mode": enumSchema(
				"replace_string | replace_lines | insert_at_line | save. Required. Use replace_string for an ordinary change to a file that already exists; use save only for a new file or a near-total rewrite.",
				writeReplaceStr, writeReplaceLn, writeInsertAt, writeSave,
			),
			"content":    strSchema("New content. Required for all modes."),
			"old_str":    strSchema("Exact text to replace. Required when mode=replace_string."),
			"start_line": intSchema("1-based start line. Required when mode=replace_lines or insert_at_line."),
			"end_line":   intSchema("1-based end line, inclusive. Required when mode=replace_lines."),
			"edits": arr(obj("object", props{
				"path":    strSchema("File to change; defaults to the top-level path."),
				"old_str": strSchema("Exact text to replace, unique in the file."),
				"content": strSchema("Replacement text."),
			}, []string{"old_str", "content"})),
		}, nil),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			p, abs, err := parseAndValidateWriteInput(raw, ws)
			if err != nil {
				return "", err
			}

			var out string
			paths := []string{abs}
			switch {
			case len(p.Edits) > 0:
				out, paths, err = writeEdits(ws, p.Path, p.Edits)
			case p.Mode == writeSave:
				out, err = writeSaveMode(ws, abs, p.Content)
			case p.Mode == writeReplaceStr:
				out, err = writeReplaceStringMode(ws, abs, p.OldStr, p.Content)
			case p.Mode == writeReplaceLn:
				out, err = writeReplaceLinesMode(ws, abs, p.StartLine, p.EndLine, p.Content)
			case p.Mode == writeInsertAt:
				out, err = writeInsertAtMode(ws, abs, p.StartLine, p.Content)
			default:
				return "", fmt.Errorf("unhandled mode")
			}
			if err != nil {
				return out, err
			}
			if ctx.Value(deferCheckKey{}) != true {
				if check := afterWrite(ctx, paths); check != "" {
					out += "\n" + check
				}
			}
			return out, nil
		},
	}
}

// writeEdit is one replacement of a multi-edit write.
type writeEdit struct {
	Path    string `json:"path"`
	OldStr  string `json:"old_str"`
	Content string `json:"content"`
}

// writeEdits applies every edit or none: a change with several hunks used to
// take one request per hunk, and a failure halfway left the files half done.
// Edits to one file apply in order, each to the result of the one before.
func writeEdits(ws Workspace, defaultPath string, edits []writeEdit) (string, []string, error) {
	type file struct {
		abs, raw, text string
		crlf           bool
		count          int
	}
	var order []*file
	files := map[string]*file{}
	var problems []string
	for i, e := range edits {
		path := e.Path
		if strings.TrimSpace(path) == "" {
			path = defaultPath
		}
		if strings.TrimSpace(path) == "" {
			problems = append(problems, fmt.Sprintf("edit %d: path is required (per edit or at the top level)", i+1))
			continue
		}
		abs := ws.ResolvePath(path)
		f := files[abs]
		if f == nil {
			data, err := os.ReadFile(abs)
			if err != nil {
				problems = append(problems, fmt.Sprintf("edit %d: %v", i+1, err))
				continue
			}
			f = &file{abs: abs, raw: string(data)}
			f.text, f.crlf = splitEOL(f.raw)
			files[abs] = f
			order = append(order, f)
		}
		oldStr, _ := splitEOL(e.OldStr)
		newStr, _ := splitEOL(e.Content)
		switch n := strings.Count(f.text, oldStr); {
		case oldStr == "":
			problems = append(problems, fmt.Sprintf("edit %d (%s): old_str is empty", i+1, path))
		case oldStr == newStr:
			problems = append(problems, fmt.Sprintf("edit %d (%s): old_str and content are identical", i+1, path))
		case n == 0:
			problems = append(problems, fmt.Sprintf("edit %d (%s): old_str not found — copy it exactly from a fresh read (edits to one file apply in order, so it must match the text after the earlier edits)", i+1, path))
		case n > 1:
			problems = append(problems, fmt.Sprintf("edit %d (%s): old_str matches %d times at %s — extend it until it is unique", i+1, path, n, matchLineSummary(f.text, oldStr)))
		default:
			f.text = strings.Replace(f.text, oldStr, newStr, 1)
			f.count++
		}
	}
	if len(problems) > 0 {
		return "", nil, fmt.Errorf("no edit applied (all or none):\n%s", strings.Join(problems, "\n"))
	}
	var paths, parts []string
	for _, f := range order {
		ws.RecordEdit(f.abs, f.raw)
		if err := WriteFileAtomic(f.abs, []byte(joinEOL(f.text, f.crlf))); err != nil {
			return "", paths, err
		}
		paths = append(paths, f.abs)
		parts = append(parts, fmt.Sprintf("%s (%d)", f.abs, f.count))
	}
	return fmt.Sprintf("applied %d edits: %s", len(edits), strings.Join(parts, ", ")), paths, nil
}

type allowShrinkKey struct{}

// withAllowShrink marks a write_file context as an intentional whole-file
// replacement (used by delegate_file when brother writes a cleaner shorter file).
func withAllowShrink(ctx context.Context) context.Context {
	return context.WithValue(ctx, allowShrinkKey{}, true)
}

type deferCheckKey struct{}

// withDeferCheck tells edit/write_file to skip intermediate afterWrite checks
// when more write calls follow in the same assistant reply, preventing false
// compile errors on multi-file batches and avoiding N-1 redundant builds.
func withDeferCheck(ctx context.Context) context.Context {
	return context.WithValue(ctx, deferCheckKey{}, true)
}

// writeSaveMode sets the file's full contents. Creates the file (and any
// missing parent dirs) if absent, replaces it if present. Reports which
// happened in the result string for the agent's benefit, but never errors on
// existence — the agent is declaring intent, not checking state.
func writeSaveMode(ws Workspace, abs, content string) (string, error) {
	return writeSaveModeOpts(ws, abs, content, false)
}

func writeSaveModeOpts(ws Workspace, abs, content string, allowShrink bool) (string, error) {
	before, statErr := os.ReadFile(abs)
	existed := statErr == nil
	if dir := filepath.Dir(abs); dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return "", err
		}
	}
	priorContent := ""
	if existed {
		priorContent = string(before)
		if !allowShrink {
			if err := rejectSuspiciousSaveShrink(abs, priorContent, content); err != nil {
				return "", err
			}
		}
		// A rewrite keeps the file's line endings, so it does not turn into a
		// whole-file diff on a CRLF checkout.
		if _, crlf := splitEOL(priorContent); crlf {
			lf, _ := splitEOL(content)
			content = joinEOL(lf, true)
		}
	}
	recordWrite(ws, abs, priorContent, existed)
	if err := WriteFileAtomic(abs, []byte(content)); err != nil {
		return "", err
	}
	if existed {
		return "saved " + abs + " (replaced)", nil
	}
	return "saved " + abs + " (created)", nil
}

func rejectSuspiciousSaveShrink(abs, oldContent, newContent string) error {
	// CONTRACT.md is explicitly shortened when the contract-first gate asks for a
	// compact contract, so never block shrinking it.
	if strings.EqualFold(filepath.Base(abs), "CONTRACT.md") {
		return nil
	}
	oldLines := lineCount(oldContent)
	newLines := lineCount(newContent)
	if oldLines < 20 {
		return nil
	}
	if oldLines-newLines < 5 {
		return nil
	}
	if len(newContent)*100 >= len(oldContent)*80 {
		return nil
	}

	return fmt.Errorf("save would replace existing %s with much shorter content (%d -> %d lines) — this often means the file was only partially carried over; use replace_string or replace_lines for a targeted edit, or re-read the file before saving a near-total rewrite", abs, oldLines, newLines)
}

func lineCount(content string) int {
	if content == "" {
		return 0
	}
	return strings.Count(content, "\n") + 1
}

func writeReplaceStringMode(ws Workspace, abs, oldStr, newStr string) (string, error) {
	before, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	raw := string(before)
	old, crlf := splitEOL(raw)
	oldStr, _ = splitEOL(oldStr)
	newStr, _ = splitEOL(newStr)

	// Caught before the match is attempted, because it explains a failure the
	// not-found message below would describe misleadingly. A caller that sends
	// the same text as both halves has written out the state it wants the file
	// to be in and used it for both fields; old_str then describes a file that
	// does not exist yet, so the match fails for a reason that has nothing to
	// do with whitespace.
	if oldStr == newStr {
		return "", fmt.Errorf("old_str and content are identical, so this edit would change nothing — old_str must be the text as it appears in the file now, content the text that should replace it")
	}

	count := strings.Count(old, oldStr)
	if count == 0 {
		// The recovery advice here used to point at replace_lines. That is
		// the wrong direction and it caused real damage: old_str not matching
		// means the caller's picture of this file is stale, and line numbers
		// derived from that same stale picture are stale too. A traced run
		// took the advice, replaced a line range computed from memory, and
		// destroyed a docstring's closing quotes — then spent two more calls
		// repairing it. Send the caller back to the file instead.
		return "", fmt.Errorf("old_str not found in %s — read the file again and copy the exact text you mean to replace, including its whitespace, rather than reconstructing it from memory", abs)
	}
	if count > 1 {
		return "", fmt.Errorf("old_str matches %d times in %s at %s — extend it with the surrounding lines that make the one you mean unique, or use replace_lines with a fresh line number", count, abs, matchLineSummary(old, oldStr))
	}
	start := strings.Index(old, oldStr)
	if start > 0 && replacementStartsWithFileHeader(old, newStr) {
		return "", fmt.Errorf("content appears to include the beginning of %s while old_str matches later in the file — this would duplicate top-level code; replace only the matched block, or use mode=save only for a genuine whole-file rewrite", abs)
	}
	after := joinEOL(strings.Replace(old, oldStr, newStr, 1), crlf)
	ws.RecordEdit(abs, raw)
	return "replaced 1 occurrence in " + abs, WriteFileAtomic(abs, []byte(after))
}

func replacementStartsWithFileHeader(oldContent, replacement string) bool {
	oldFirst := firstMeaningfulLine(oldContent)
	replacementFirst := firstMeaningfulLine(replacement)
	return oldFirst != "" && replacementFirst == oldFirst
}

func firstMeaningfulLine(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

func matchLineSummary(content, needle string) string {
	if needle == "" {
		return "unknown lines"
	}

	var lines []string
	for offset := 0; ; {
		idx := strings.Index(content[offset:], needle)
		if idx < 0 {
			break
		}
		start := offset + idx
		line := 1 + strings.Count(content[:start], "\n")
		lines = append(lines, fmt.Sprintf("line %d", line))
		offset = start + len(needle)
		if len(lines) == 5 {
			if strings.Contains(content[offset:], needle) {
				lines = append(lines, "...")
			}
			break
		}
	}
	if len(lines) == 0 {
		return "unknown lines"
	}
	return strings.Join(lines, ", ")
}

func writeReplaceLinesMode(ws Workspace, abs string, startLine, endLine int, content string) (string, error) {
	before, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	raw := string(before)
	old, crlf := splitEOL(raw)
	content, _ = splitEOL(content)
	lines := strings.Split(old, "\n")
	if startLine > len(lines) {
		return "", fmt.Errorf("start_line %d is past end of file (%d lines)", startLine, len(lines))
	}
	if endLine > len(lines) {
		endLine = len(lines)
	}
	head := lines[:startLine-1]
	tail := lines[endLine:]
	replacement := strings.Split(strings.TrimRight(content, "\n"), "\n")
	newLines := append(append(append([]string{}, head...), replacement...), tail...)
	after := joinEOL(strings.Join(newLines, "\n"), crlf)
	ws.RecordEdit(abs, raw)
	return fmt.Sprintf("replaced lines %d-%d in %s", startLine, endLine, abs), WriteFileAtomic(abs, []byte(after))
}

func writeInsertAtMode(ws Workspace, abs string, startLine int, content string) (string, error) {
	before, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	raw := string(before)
	old, crlf := splitEOL(raw)
	content, _ = splitEOL(content)
	lines := strings.Split(old, "\n")
	if startLine > len(lines)+1 {
		return "", fmt.Errorf("start_line %d is past end of file (%d lines)", startLine, len(lines))
	}
	head := lines[:startLine-1]
	tail := lines[startLine-1:]
	insert := strings.Split(strings.TrimRight(content, "\n"), "\n")
	newLines := append(append(append([]string{}, head...), insert...), tail...)
	after := joinEOL(strings.Join(newLines, "\n"), crlf)
	ws.RecordEdit(abs, raw)
	return fmt.Sprintf("inserted at line %d in %s", startLine, abs), WriteFileAtomic(abs, []byte(after))
}

// splitEOL returns content with LF line endings and whether the file mainly
// uses CRLF. Edits are matched and applied on the LF text: a model copies what
// read showed it, and read shows lines, not carriage returns. On a CRLF
// checkout (git core.autocrlf on Windows) every multi-line old_str failed to
// match, and line-based edits wrote LF lines into CRLF files.
func splitEOL(content string) (string, bool) {
	crlfs := strings.Count(content, "\r\n")
	if crlfs == 0 {
		return content, false
	}
	return strings.ReplaceAll(content, "\r\n", "\n"), crlfs*2 >= strings.Count(content, "\n")
}

// joinEOL writes LF text back in the file's own line-ending style.
func joinEOL(lf string, crlf bool) string {
	if !crlf {
		return lf
	}
	return strings.ReplaceAll(lf, "\n", "\r\n")
}
