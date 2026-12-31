package axon

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// errorPattern marks lines worth keeping from output a tail cut off. The cause
// of a failure is often printed first (the compiler's first error, the
// failing test's name) and the tail holds only the summary.
var errorPattern = regexp.MustCompile(`(?i)(\berror\b|\berr:|\bfail(ed|ure|s)?\b|\bpanic\b|exception|\bfatal\b|\bundefined\b|cannot |not found|traceback|^\s*at .+:\d+)`)

// errorKeywords holds a lowercase literal from every errorPattern branch.
// A line holding none of them cannot match, and finding them with
// bytes.Index is far faster than running the regex over every byte.
var errorKeywords = [][]byte{[]byte("error"), []byte("err:"), []byte("fail"), []byte("panic"), []byte("exception"), []byte("fatal"), []byte("undefined"), []byte("cannot "), []byte("not found"), []byte("traceback"), []byte("at ")}

// numberedErrorLines is errorLines as a list, its line numbers shifted by the
// lines dropped before out began.
func numberedErrorLines(out string, hidden, offset int) []string {
	if hidden <= 0 {
		return nil
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	var kept []string
	for i, line := range lines[:min(hidden, len(lines))] {
		if errorPattern.MatchString(line) {
			kept = append(kept, fmt.Sprintf("%d: %s", offset+i+1, truncateRunes(strings.TrimRight(line, "\r"), 400)))
		}
	}
	return kept
}

// maxRescuedLines bounds the error lines kept from hidden output.
const maxRescuedLines = 25

func tailN(s string, n int) (string, int) {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) <= n {
		return s, 0
	}
	return strings.Join(lines[len(lines)-n:], "\n"), len(lines) - n
}

// tailBuf keeps the last limit bytes of a command's output, cut at line
// boundaries. Lines that scroll out of it are counted, and the ones that look
// like errors are kept, so a long build's first error and its final summary
// both survive however much it prints in between.
type tailBuf struct {
	mu      sync.Mutex
	limit   int
	tail    []byte
	partial []byte // start of a dropped line whose end is still in tail
	dropped int    // complete lines dropped
	errs    []string
	moreErr bool
	sink    io.Writer // once a command moves to the background, its output also goes here
}

// handOff sends all later output to w as well and returns what was printed so far.
func (b *tailBuf) handOff(w io.Writer) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sink = w
	return string(b.tail)
}

func (b *tailBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sink != nil {
		_, _ = b.sink.Write(p)
	}
	b.tail = append(b.tail, p...)
	if len(b.tail) <= b.limit {
		return len(p), nil
	}
	cut := len(b.tail) - b.limit
	if i := bytes.IndexByte(b.tail[cut:], '\n'); i >= 0 {
		cut += i + 1
	}
	b.drop(b.tail[:cut])
	b.tail = append(make([]byte, 0, b.limit+len(p)), b.tail[cut:]...)
	return len(p), nil
}

// drop counts the complete lines in d and rescues the error-looking ones.
// The regex runs once over the whole chunk, not once per line: per-line
// matching made a 2M-line build log take over 20s on Linux.
func (b *tailBuf) drop(d []byte) {
	last := bytes.LastIndexByte(d, '\n')
	if last < 0 {
		b.keepPartial(d)
		return
	}
	chunk := d[:last+1]
	if len(b.partial) > 0 {
		chunk = append(append([]byte(nil), b.partial...), chunk...)
		b.partial = b.partial[:0]
	}
	base := b.dropped
	b.dropped += bytes.Count(chunk, []byte{'\n'})
	if !b.moreErr {
		b.rescue(chunk, base)
	}
	b.keepPartial(d[last+1:])
}

// rescue keeps the error-looking lines of chunk, which starts at line base+1.
func (b *tailBuf) rescue(chunk []byte, base int) {
	lower := bytes.ToLower(chunk)
	var starts []int
	for _, kw := range errorKeywords {
		for off := 0; off < len(lower); {
			i := bytes.Index(lower[off:], kw)
			if i < 0 {
				break
			}
			pos := off + i
			starts = append(starts, bytes.LastIndexByte(lower[:pos], '\n')+1)
			// chunk ends with a newline, so there is always a next one
			off = pos + bytes.IndexByte(lower[pos:], '\n') + 1
		}
	}
	slices.Sort(starts)
	starts = slices.Compact(starts)
	line, at := base+1, 0
	for _, start := range starts {
		line += bytes.Count(chunk[at:start], []byte{'\n'})
		at = start
		stop := start + bytes.IndexByte(chunk[start:], '\n')
		text := strings.TrimRight(string(chunk[start:stop]), "\r")
		if !errorPattern.MatchString(text) {
			continue
		}
		if len(b.errs) >= maxRescuedLines {
			b.moreErr = true
			return
		}
		b.errs = append(b.errs, fmt.Sprintf("%d: %s", line, truncateRunes(text, 400)))
	}
}

func (b *tailBuf) keepPartial(d []byte) {
	if len(b.partial) < 4096 {
		b.partial = append(b.partial, d[:min(len(d), 4096-len(b.partial))]...)
	}
}

// snapshot returns the kept tail, how many whole lines were dropped before
// it, and the error lines among them. Safe while writes are still arriving.
func (b *tailBuf) snapshot() (string, int, []string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.tail), b.dropped, append([]string(nil), b.errs...), b.moreErr
}

// looksBinary reports output that is not text: a NUL byte, or more than one
// byte in ten that is not valid UTF-8 or is a control character.
func looksBinary(s string) bool {
	if strings.IndexByte(s, 0) >= 0 {
		return true
	}
	bad := 0
	for _, r := range s {
		if r == utf8.RuneError || (r < 0x20 && r != '\n' && r != '\r' && r != '\t' && r != 0x1b) {
			bad++
		}
	}
	return bad*10 > len(s) && len(s) > 0
}

// ansiEscape matches terminal colour and cursor codes, which only cost tokens.
var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\x5c)`)
