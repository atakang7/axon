package undo

import (
	"regexp"
	"runtime"
	"strings"
)

// ignores are the lines of a project's .gitignore files, outermost first. The
// last one that fits decides, as in git.
type ignores []ignore

type ignore struct {
	fits    *regexp.Regexp
	back    bool // "!": not left out after all
	folders bool // only folders
}

// flags: where names differ in more than case, so do git's.
var flags = map[bool]string{true: "(?is)", false: "(?s)"}[runtime.GOOS == "windows" || runtime.GOOS == "darwin"]

// and adds the .gitignore of a folder.
func (all ignores) and(dir, text string) ignores {
	all = all[:len(all):len(all)] // the folder beside this one has its own
	for line := range strings.Lines(strings.TrimPrefix(text, "\ufeff")) {
		line = strings.TrimRight(line, "\r\n")
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, `\ `) {
			line = line[:len(line)-1]
		}
		if line == "" || line[0] == '#' {
			continue
		}
		var g ignore
		if line[0] == '!' {
			g.back, line = true, line[1:]
		}
		if strings.HasSuffix(line, "/") {
			g.folders, line = true, strings.TrimSuffix(line, "/")
		}
		if line == "" {
			continue
		}
		start := "^"
		if dir != "" {
			start += regexp.QuoteMeta(dir) + "/"
		}
		if !strings.Contains(line, "/") {
			start += "(?:.*/)?" // without a slash it fits at any depth
		}
		re, err := regexp.Compile(flags + start + globRe(strings.TrimPrefix(line, "/")) + "$")
		if err != nil {
			continue
		}
		g.fits = re
		all = append(all, g)
	}
	return all
}

// out reports whether a path is left out.
func (all ignores) out(p string, folder bool) bool {
	for i := len(all) - 1; i >= 0; i-- {
		if g := all[i]; (folder || !g.folders) && g.fits.MatchString(p) {
			return !g.back
		}
	}
	return false
}

func globRe(glob string) string {
	var b strings.Builder
	for i := 0; i < len(glob); i++ {
		rest := glob[i:]
		switch c := glob[i]; {
		case strings.HasPrefix(rest, "**/") && (i == 0 || glob[i-1] == '/'):
			b.WriteString("(?:.*/)?")
			i += 2
		case rest == "**" && i > 0 && glob[i-1] == '/':
			b.WriteString(".+")
			i++
		case c == '*':
			b.WriteString("[^/]*")
		case c == '?':
			b.WriteString("[^/]")
		case c == '[' && strings.IndexByte(rest[1:], ']') > 0:
			end := 1 + strings.IndexByte(rest[1:], ']')
			set := rest[1:end]
			b.WriteByte('[')
			if set[0] == '!' || set[0] == '^' {
				b.WriteByte('^')
				set = set[1:]
			}
			b.WriteString(strings.NewReplacer(`\`, `\\`, `[`, `\[`, `^`, `\^`).Replace(set) + "]")
			i += end
		case c == '\\' && len(rest) > 1:
			i++
			b.WriteString(regexp.QuoteMeta(glob[i : i+1]))
		default:
			if c < 0x80 {
				b.WriteString(regexp.QuoteMeta(string(c)))
			} else {
				b.WriteByte(c) // part of a longer letter
			}
		}
	}
	return b.String()
}
