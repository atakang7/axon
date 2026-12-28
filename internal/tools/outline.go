package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Deterministic code map: the directory tree and each file's declarations,
// with line numbers, found by pattern and not by a model. Locating code is
// the bulk of a coding agent's requests (a traced run on 2026-10-24 spent its
// first 60 requests reading directories and paging through files one at a
// time); a map answers "where is X" in one call, for free, in milliseconds.

// SkipDirs are never listed or walked: generated, vendored or tool state.
var SkipDirs = map[string]bool{
	".git": true, "node_modules": true, "vendor": true, "dist": true, "build": true,
	"target": true, "out": true, ".gradle": true, ".idea": true, ".vscode": true,
	"__pycache__": true, ".venv": true, "venv": true, ".next": true, ".cache": true,
	"coverage": true, ".dart_tool": true, "Pods": true, ".terraform": true,
}

// declPatterns find a language's declarations, one line each.
var declPatterns = map[string]*regexp.Regexp{
	".go":    regexp.MustCompile(`^(func|type|var|const)\b`),
	".py":    regexp.MustCompile(`^\s*(async\s+def|def|class)\s+\w`),
	".js":    regexp.MustCompile(`^\s*(export\s+)?(default\s+)?(async\s+)?(function\*?|class)\s+\w|^(export\s+)?(const|let|var)\s+\w+\s*=`),
	".ts":    regexp.MustCompile(`^\s*(export\s+)?(default\s+)?(declare\s+)?(abstract\s+)?(async\s+)?(function\*?|class|interface|type|enum|namespace)\s+\w|^(export\s+)?(const|let)\s+\w+\s*[=:]`),
	".kt":    regexp.MustCompile(`^\s*((public|private|protected|internal|open|abstract|override|data|sealed|suspend|inline|enum|annotation|inner|value|operator|tailrec|lateinit|const)\s+)*(fun|class|interface|object|typealias)\b`),
	".java":  regexp.MustCompile(`^\s*((public|private|protected|static|final|abstract|sealed|synchronized|default)\s+)*(class|interface|enum|record|@interface)\s+\w|^\s+((public|private|protected|static|final|abstract|synchronized)\s+)+[\w<>\[\], ?]+\s+\w+\s*\(`),
	".rs":    regexp.MustCompile(`^\s*(pub(\([\w:]+\))?\s+)?(async\s+)?(unsafe\s+)?(fn|struct|enum|trait|impl|mod|type|macro_rules!)\b`),
	".rb":    regexp.MustCompile(`^\s*(def|class|module)\s+\w`),
	".swift": regexp.MustCompile(`^\s*((public|private|internal|fileprivate|open|static|final|override|mutating)\s+)*(func|class|struct|enum|protocol|extension|actor)\s+\w`),
	".cs":    regexp.MustCompile(`^\s*((public|private|protected|internal|static|sealed|abstract|partial|async|override|virtual)\s+)+(class|interface|struct|enum|record|[\w<>\[\],]+\s+\w+\s*\()`),
	".php":   regexp.MustCompile(`^\s*((public|private|protected|static|abstract|final)\s+)*(function|class|interface|trait|enum)\s+\w`),
	".sh":    regexp.MustCompile(`^\s*(function\s+\w+|\w+\s*\(\)\s*\{)`),
	".md":    regexp.MustCompile(`^#{1,3}\s`),
}

func DeclPattern(path string) *regexp.Regexp {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".tsx", ".mts", ".cts":
		ext = ".ts"
	case ".jsx", ".mjs", ".cjs":
		ext = ".js"
	case ".kts":
		ext = ".kt"
	case ".bash":
		ext = ".sh"
	case ".markdown":
		ext = ".md"
	}
	return declPatterns[ext]
}

const treeEntries = 300 // entries a directory listing shows

// dirTree lists a directory two levels deep, generated and tool directories
// left out, so one call shows a project's layout instead of one call per
// directory.
func dirTree(abs string) (string, error) {
	entries, err := os.ReadDir(abs)
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "[directory: " + abs + " — empty]", nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "[directory: %s — %d entries, shown two levels deep; trailing '/' = subdir; generated and tool dirs left out]\n", abs, len(entries))
	shown := 0
	var walk func(dir, indent string, depth int)
	walk = func(dir, indent string, depth int) {
		list, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		sort.SliceStable(list, func(i, j int) bool { return list[i].IsDir() && !list[j].IsDir() })
		for i, e := range list {
			if shown >= treeEntries {
				fmt.Fprintf(&b, "%s[%d more entries]\n", indent, len(list)-i)
				return
			}
			name := e.Name()
			if !e.IsDir() {
				shown++
				fmt.Fprintf(&b, "%s%s\n", indent, name)
				continue
			}
			if SkipDirs[name] || (depth > 0 && strings.HasPrefix(name, ".")) {
				continue
			}
			shown++
			sub, _ := os.ReadDir(filepath.Join(dir, name))
			if depth > 0 {
				fmt.Fprintf(&b, "%s%s/ (%d entries)\n", indent, name, len(sub))
				continue
			}
			fmt.Fprintf(&b, "%s%s/\n", indent, name)
			if len(sub) > 0 {
				walk(filepath.Join(dir, name), indent+"  ", depth+1)
			}
		}
	}
	walk(abs, "", 0)
	return strings.TrimRight(b.String(), "\n"), nil
}
