package audio

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// ClauseSplitter chunks a live LLM token stream into natural spoken clauses so
// TTS synthesis can start on Clause 1 while the LLM is still streaming Clause 2.
//
// Design properties:
//   - Never splits inside Fish Audio vocal tags like [softly], [sighs], [pause].
//   - Emits the FIRST clause eagerly (>= FirstMinRunes) to minimize time-to-voice,
//     then uses NextMinRunes on subsequent clauses for smooth prosody.
//   - Never emits a clause made solely of vocal tags with no spoken words.
type ClauseSplitter struct {
	FirstMinRunes int
	NextMinRunes  int
	HardMaxRunes  int

	buf     strings.Builder
	emitted int
}

// NewClauseSplitter returns a splitter tuned for conversational Fish Audio TTS.
func NewClauseSplitter() *ClauseSplitter {
	return &ClauseSplitter{
		FirstMinRunes: 22,
		NextMinRunes:  48,
		HardMaxRunes:  220,
	}
}

// Push appends a streamed token chunk and returns zero or more complete clauses
// ready for immediate TTS synthesis.
func (s *ClauseSplitter) Push(chunk string) []string {
	if chunk == "" {
		return nil
	}
	s.buf.WriteString(chunk)
	var out []string
	for {
		clause, rest, ok := s.tryCut(s.buf.String())
		if !ok {
			break
		}
		s.buf.Reset()
		s.buf.WriteString(rest)
		if trimmed := strings.TrimSpace(clause); hasSpokenWord(trimmed) {
			out = append(out, trimmed)
			s.emitted++
		} else if trimmed != "" {
			// Pure vocal tag like "[softly]" — prepend it to the remaining buffer
			// so it stays attached to the words it colors.
			combined := trimmed + " " + strings.TrimLeft(s.buf.String(), " ")
			s.buf.Reset()
			s.buf.WriteString(combined)
			break
		}
	}
	return out
}

// Flush drains any remaining text at the end of the LLM stream.
func (s *ClauseSplitter) Flush() string {
	rem := strings.TrimSpace(s.buf.String())
	s.buf.Reset()
	if !hasSpokenWord(rem) {
		return ""
	}
	s.emitted++
	return rem
}

func (s *ClauseSplitter) minRunes() int {
	if s.emitted == 0 {
		if s.FirstMinRunes > 0 {
			return s.FirstMinRunes
		}
		return 22
	}
	if s.NextMinRunes > 0 {
		return s.NextMinRunes
	}
	return 48
}

func (s *ClauseSplitter) maxRunes() int {
	if s.HardMaxRunes > 0 {
		return s.HardMaxRunes
	}
	return 220
}

func (s *ClauseSplitter) tryCut(text string) (clause, rest string, ok bool) {
	minR := s.minRunes()
	maxR := s.maxRunes()

	inBracket := 0
	runes := 0
	lastSpaceIdx := -1

	for i := 0; i < len(text); {
		r, w := utf8.DecodeRuneInString(text[i:])
		runes++
		switch r {
		case '[':
			inBracket++
		case ']':
			if inBracket > 0 {
				inBracket--
			}
		}
		if inBracket == 0 {
			if unicode.IsSpace(r) {
				lastSpaceIdx = i
			}
			if runes >= minR {
				// Strong sentence / breath boundary followed by whitespace or newline.
				if r == '\n' {
					cut := i + w
					if hasSpokenWord(text[:cut]) {
						return text[:cut], text[cut:], true
					}
				}
				if r == '.' || r == '?' || r == '!' || r == '…' || r == ';' || r == '—' {
					// Consume consecutive punctuation (e.g. "..." or "?!").
					end := i + w
					for end < len(text) {
						nr, nw := utf8.DecodeRuneInString(text[end:])
						if nr == '.' || nr == '?' || nr == '!' || nr == '"' || nr == '\'' || nr == ')' {
							end += nw
						} else {
							break
						}
					}
					// Avoid splitting decimals like "3.5" or domains like "render.com":
					// require trailing whitespace after punctuation before cutting.
					if end < len(text) {
						nr, nw := utf8.DecodeRuneInString(text[end:])
						if unicode.IsSpace(nr) && hasSpokenWord(text[:end]) {
							return text[:end], text[end+nw:], true
						}
					}
				}
			}
			if runes >= maxR && lastSpaceIdx > 0 && hasSpokenWord(text[:lastSpaceIdx]) {
				return text[:lastSpaceIdx], text[lastSpaceIdx+1:], true
			}
		}
		i += w
	}
	return "", "", false
}

// hasSpokenWord reports whether s contains at least one letter or digit outside
// [...] vocal cue tags.
func hasSpokenWord(s string) bool {
	inBracket := 0
	for _, r := range s {
		switch r {
		case '[':
			inBracket++
		case ']':
			if inBracket > 0 {
				inBracket--
			}
		default:
			if inBracket == 0 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
				return true
			}
		}
	}
	return false
}
