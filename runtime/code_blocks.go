package axon

import (
	"regexp"
	"strings"
)

var fenceLine = regexp.MustCompile("^(`{3,})[^`]*$")

// codeBlocks returns the finished fenced blocks of a reply, in order, and the
// text around them. A block ends only at a fence at least as long as the one
// that opened it, so code that itself contains fences survives. When no fenced
// blocks are present, it falls back to extracting ChatGPT Web DOM-rendered
// code blocks ("Go\n\npackage ..."), which lack backticks when read via innerText.
func codeBlocks(reply string) (blocks []string, rest string) {
	var around, block []string
	open := 0
	for _, line := range strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n") {
		m := fenceLine.FindStringSubmatch(line)
		switch {
		case open == 0 && m != nil:
			open, block = len(m[1]), nil
		case open > 0 && m != nil && len(m[1]) >= open && strings.Trim(line, "`") == "":
			blocks = append(blocks, strings.Join(block, "\n")+"\n")
			open = 0
		case open > 0:
			block = append(block, line)
		default:
			around = append(around, line)
		}
	}
	if len(blocks) > 0 {
		return blocks, strings.TrimSpace(strings.Join(around, "\n"))
	}
	return unfencedCodeBlocks(reply)
}

var domLangHeader = map[string]bool{
	"go": true, "golang": true, "python": true, "py": true,
	"javascript": true, "js": true, "typescript": true, "ts": true,
	"tsx": true, "jsx": true, "rust": true, "rs": true, "java": true,
	"c": true, "cpp": true, "c++": true, "csharp": true, "c#": true,
	"html": true, "css": true, "sql": true, "json": true, "yaml": true,
	"yml": true, "toml": true, "bash": true, "sh": true, "shell": true,
	"ruby": true, "php": true, "swift": true, "kotlin": true,
}

var trapLineRe = regexp.MustCompile(`(?i)^(traps?|notes?|caveats?|gotchas?|summary)\s*:|^[-*]\s+[A-Z]|^\d+\.\s+[A-Z]`)

var codeLeadRe = regexp.MustCompile(`^(const|let|var|function|class|export|import|return|if|else|for|while|switch|try|catch|finally|throw|new|type|func|package|def|from|async|await|public|private|protected|static|struct|enum|interface|module|default|case)\b`)

var proseSentenceRe = regexp.MustCompile(`^([A-Z][a-z'_-]+|[a-z][a-zA-Z0-9_]*\([^)]*\))\s+[a-zA-Z]`)

func isTrailingProse(raw, trimmed string) bool {
	if trimmed == "" || strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t") {
		return false
	}
	if trapLineRe.MatchString(trimmed) {
		return true
	}
	if codeLeadRe.MatchString(trimmed) || !proseSentenceRe.MatchString(trimmed) {
		return false
	}
	if len(strings.Fields(trimmed)) < 3 || strings.ContainsAny(trimmed, "={}") || strings.Contains(trimmed, "->") || strings.Contains(trimmed, "=>") {
		return false
	}
	if strings.Contains(trimmed, ";") && !strings.HasSuffix(trimmed, ".") && !strings.HasSuffix(trimmed, "!") {
		return false
	}
	return true
}

// unfencedCodeBlocks recovers code blocks from ChatGPT Web DOM innerText,
// where each block starts with a bare language label line (e.g. "Go", "Python")
// followed by a blank line (or "Copy code") and the code itself.
func unfencedCodeBlocks(reply string) (blocks []string, rest string) {
	lines := strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n")
	var around []string
	var cur []string
	inBlock := false
	flush := func() {
		if !inBlock {
			return
		}
		// Trim trailing blank lines and any trailing prose/traps section.
		for len(cur) > 0 && strings.TrimSpace(cur[len(cur)-1]) == "" {
			cur = cur[:len(cur)-1]
		}
		if len(cur) > 0 {
			blocks = append(blocks, strings.Join(cur, "\n")+"\n")
		}
		cur = nil
		inBlock = false
	}
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		low := strings.ToLower(trimmed)
		if domLangHeader[low] {
			// A DOM code header is followed by a blank line or "Copy code", then code.
			j := i + 1
			for j < len(lines) && (strings.TrimSpace(lines[j]) == "" || strings.EqualFold(strings.TrimSpace(lines[j]), "copy code") || strings.EqualFold(strings.TrimSpace(lines[j]), "copy")) {
				j++
			}
			if j > i+1 && j < len(lines) {
				flush()
				inBlock = true
				i = j - 1
				continue
			}
		}
		if inBlock {
			// Trailing prose/traps after a blank line ends the code block.
			if len(cur) > 0 && strings.TrimSpace(cur[len(cur)-1]) == "" && isTrailingProse(lines[i], trimmed) {
				flush()
				around = append(around, lines[i])
				continue
			}
			cur = append(cur, lines[i])
		} else {
			around = append(around, lines[i])
		}
	}
	flush()
	if len(blocks) == 0 {
		return nil, strings.TrimSpace(reply)
	}
	return blocks, strings.TrimSpace(strings.Join(around, "\n"))
}
