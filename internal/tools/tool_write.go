package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ---------------------------------------------------------------------------
// WRITE
// ---------------------------------------------------------------------------

type allowShrinkKey struct{}

// WithAllowShrink marks a write_file context as an intentional whole-file
// replacement (used by delegate_file when brother writes a cleaner shorter file).
func WithAllowShrink(ctx context.Context) context.Context {
	return context.WithValue(ctx, allowShrinkKey{}, true)
}

type deferCheckKey struct{}

// WithDeferCheck tells edit/write_file to skip intermediate afterWrite checks
// when more write calls follow in the same assistant reply, preventing false
// compile errors on multi-file batches and avoiding N-1 redundant builds.
func WithDeferCheck(ctx context.Context) context.Context {
	return context.WithValue(ctx, deferCheckKey{}, true)
}

func writeSaveModeOpts(ws Workspace, abs, content string, allowShrink bool) (string, error) {
	changing.Lock()
	defer changing.Unlock()
	before, err := os.ReadFile(abs)
	if err != nil && !os.IsNotExist(err) {
		return "", err // it is there: taken for new, undo would delete it
	}
	existed := err == nil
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

	return fmt.Errorf("save would replace existing %s with much shorter content (%d -> %d lines) — this often means the file was only partially carried over; change only the part you mean with edit, or, to really replace all of it, delete the file first", abs, oldLines, newLines)
}

func lineCount(content string) int {
	if content == "" {
		return 0
	}
	return strings.Count(content, "\n") + 1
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
