// Package writecheck checks files right after they are written: every write result says whether the files it touched
// still parse and build, so a broken edit is seen in the same result that
// made it, not one or two requests later when a build happens to run. This is
// the cheapest verification there is: no model call, no decision to check.
//
// The checks are fast and local to what was written: Go files are gofmt'ed
// and their package is built (vetted, for a _test.go file); JSON is parsed;
// Python is compiled; JavaScript is syntax-checked by node. A language with
// no check gets none. A tool that is not installed is skipped.
package writecheck

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/runtime/internal/proctree"
)

// checkTimeout bounds one check; a slow build must not stall the write.
const checkTimeout = 45 * time.Second

// checkOutputLines bounds what a failed check reports.
const checkOutputLines = 20

// Checker runs the checks. Its zero value runs them as ordinary programs.
type Checker struct {
	// Enclose, when set, prepares each program before it starts, so a check
	// runs in the same place as the tools. On an error the check is skipped.
	Enclose func(*exec.Cmd) error
	// Temp is where a check keeps its own files; "" is the system's place.
	Temp string
}

// Run formats and checks the files a write touched and returns the
// line to append to its result, or "" when nothing applies.
func (c Checker) Run(ctx context.Context, paths []string) string {
	var lines []string
	ran := map[string]bool{}        // checks that ran, named in an ok result
	goDirs := map[string][]string{} // package dir -> files written there
	for _, p := range paths {
		switch strings.ToLower(filepath.Ext(p)) {
		case ".go":
			if msg := goSyntax(p); msg != "" {
				lines = append(lines, msg)
				continue
			}
			c.gofmtFile(ctx, p)
			goDirs[filepath.Dir(p)] = append(goDirs[filepath.Dir(p)], p)
		case ".json":
			ran["json"] = true
			if msg := jsonSyntax(p); msg != "" {
				lines = append(lines, msg)
			}
		case ".py":
			if py := Python(); py != "" {
				ran["py_compile"] = true
				if msg := c.runCheck(ctx, filepath.Dir(p), py, "-m", "py_compile", p); msg != "" {
					lines = append(lines, "python: "+msg)
				}
			}
		case ".js", ".mjs", ".cjs":
			if _, err := exec.LookPath("node"); err == nil {
				ran["node --check"] = true
				if msg := c.runCheck(ctx, filepath.Dir(p), "node", "--check", p); msg != "" {
					lines = append(lines, "node --check: "+msg)
				}
			}
		case ".html", ".htm":
			msg, n := c.htmlScripts(ctx, p)
			if n > 0 {
				ran["node --check of inline scripts"] = true
			}
			if msg != "" {
				lines = append(lines, msg)
			}
		}
	}
	dirs := make([]string, 0, len(goDirs))
	for d := range goDirs {
		dirs = append(dirs, d)
	}
	sort.Strings(dirs)
	built := false
	for _, d := range dirs {
		msg, didBuild := c.goBuild(ctx, d, goDirs[d])
		built = built || didBuild
		if msg != "" {
			lines = append(lines, msg)
		}
	}
	if len(lines) == 0 {
		// Say which checks passed, so the model does not run them again.
		if built {
			ran["gofmt, go build"] = true
		}
		if len(ran) == 0 {
			return ""
		}
		names := make([]string, 0, len(ran))
		for n := range ran {
			names = append(names, n)
		}
		sort.Strings(names)
		return "check: ok (" + strings.Join(names, ", ") + ") — no need to re-run it"
	}
	return "check: FAILED — fix the reported line(s) with edit (do not rewrite the whole file)\n" + strings.Join(lines, "\n")
}

func (c Checker) enclose(cmd *exec.Cmd) error {
	if c.Enclose == nil {
		return nil
	}
	return c.Enclose(cmd)
}

func goSyntax(path string) string {
	src, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if _, err := parser.ParseFile(token.NewFileSet(), path, src, parser.AllErrors); err != nil {
		return "go syntax: " + firstLines(err.Error(), checkOutputLines)
	}
	return ""
}

func (c Checker) gofmtFile(ctx context.Context, path string) {
	bin, err := exec.LookPath("gofmt")
	if err != nil {
		goBin, gerr := exec.LookPath("go")
		if gerr != nil {
			return
		}
		bin = filepath.Join(filepath.Dir(goBin), "gofmt")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-w", path)
	if c.enclose(cmd) == nil {
		_ = cmd.Run()
	}
}

// goBuild compiles the package in dir; a written test file vets the package
// with its tests, which compiles them without running them. It reports
// whether a build ran at all.
func (c Checker) goBuild(ctx context.Context, dir string, files []string) (string, bool) {
	if _, err := exec.LookPath("go"); err != nil || !inGoModule(dir) {
		return "", false
	}
	args := []string{"build", "-o", os.DevNull, "."}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			args = []string{"vet", "."}
			break
		}
	}
	if msg := c.runCheck(ctx, dir, "go", args...); msg != "" {
		return "go " + args[0] + " (" + dir + "): " + msg, true
	}
	return "", true
}

func inGoModule(dir string) bool {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	for d := dir; ; {
		if _, err := os.Stat(filepath.Join(d, "go.mod")); err == nil {
			return true
		}
		parent := filepath.Dir(d)
		if parent == d {
			return false
		}
		d = parent
	}
}

func jsonSyntax(path string) string {
	data, err := os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		if se, ok := err.(*json.SyntaxError); ok {
			off := int(se.Offset)
			if off < 0 {
				off = 0
			} else if off > len(data) {
				off = len(data)
			}
			line := 1 + bytes.Count(data[:off], []byte("\n"))
			return fmt.Sprintf("json (%s): line %d: %v", path, line, err)
		}
		return fmt.Sprintf("json (%s): %v", path, err)
	}
	return ""
}

// Python is the first Python that actually runs. On Windows
// "python3" is often the Microsoft Store stub, which exists on PATH and only
// prints an install hint; a check run with it reported that hint as a failure.
func Python() string {
	pythonOnce.Do(func() {
		for _, name := range []string{"python3", "python"} {
			if _, err := exec.LookPath(name); err != nil {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := exec.CommandContext(ctx, name, "-c", "import sys").Run()
			slow := ctx.Err() != nil
			cancel()
			// The stub fails at once. One that is still starting is a real
			// Python on a busy machine, and this answer is kept for good.
			if err == nil || slow {
				pythonName = name
				return
			}
		}
	})
	return pythonName
}

var (
	pythonOnce sync.Once
	pythonName string
)

// runCheck runs one check command and returns its output when it failed, ""
// when it passed or could not run at all.
func (c Checker) runCheck(ctx context.Context, dir, name string, args ...string) string {
	if name == "" {
		return ""
	}
	if _, err := exec.LookPath(name); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	cmd := proctree.Command(ctx, name, args...)
	cmd.Dir = dir
	if c.enclose(cmd) != nil {
		return ""
	}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return ""
	}
	if ctx.Err() != nil {
		return "" // too slow to be a check; the oracle will tell
	}
	if _, ok := err.(*exec.ExitError); !ok {
		return ""
	}
	return firstLines(strings.TrimSpace(string(out)), checkOutputLines)
}

func firstLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return strings.Join(lines[:n], "\n") + fmt.Sprintf("\n[%d more lines]", len(lines)-n)
}

// inlineScript matches the inline <script> elements of a page.
var inlineScript = regexp.MustCompile(`(?is)<script([^>]*)>(.*?)</script>`)

// htmlScripts syntax-checks a page's inline scripts with node, modules as
// .mjs. It returns the failures and how many scripts it checked.
func (c Checker) htmlScripts(ctx context.Context, path string) (string, int) {
	if _, err := exec.LookPath("node"); err != nil {
		return "", 0
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0
	}
	var fails []string
	n := 0
	for i, m := range inlineScript.FindAllStringSubmatch(string(data), -1) {
		attrs, body := strings.ToLower(m[1]), m[2]
		if strings.Contains(attrs, "src=") || strings.TrimSpace(body) == "" ||
			(strings.Contains(attrs, "type=") && !strings.Contains(attrs, "module") && !strings.Contains(attrs, "javascript")) {
			continue
		}
		ext := ".js"
		if strings.Contains(attrs, "module") {
			ext = ".mjs"
		}
		tmp, err := os.CreateTemp(c.Temp, "inline-*"+ext)
		if err != nil {
			return strings.Join(fails, "\n"), n
		}
		_, _ = tmp.WriteString(body)
		_ = tmp.Close()
		n++
		if msg := c.runCheck(ctx, filepath.Dir(path), "node", "--check", tmp.Name()); msg != "" {
			fails = append(fails, fmt.Sprintf("inline <script> #%d: %s", i+1, strings.ReplaceAll(msg, tmp.Name(), "script")))
		}
		_ = os.Remove(tmp.Name())
	}
	return strings.Join(fails, "\n"), n
}
