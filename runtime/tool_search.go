package axon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// SEARCH
// ---------------------------------------------------------------------------

const searchDescription = `Search file contents across the workspace, literal or regex. To find a definition, search for its declaration syntax in that language.`

func SearchTool(ws Workspace, lim Limits) Tool {
	return Tool{
		Name:        toolSearch,
		Description: searchDescription,
		Schema: obj("object", props{
			"query":          strSchema("Text or regex pattern, depending on mode."),
			"mode":           enumSchema("literal | regex. Optional; defaults to literal.", searchLiteral, searchRegex),
			"path":           strSchema("Optional search root. Default '.'."),
			"globs":          arr(strSchema("Optional rg glob filters, e.g. '*.go'.")),
			"case_sensitive": boolSchema("Match case. Default false (rg --ignore-case)."),
			"max_matches":    intSchema("Cap total matches. Defaults to AXON_SEARCH_LIMIT."),
		}, []string{"query"}),
		Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var p searchInput
			if err := json.Unmarshal(raw, &p); err != nil {
				return "", err
			}
			if strings.TrimSpace(p.Query) == "" && strings.TrimSpace(p.Literal) != "" {
				p.Query = p.Literal
				if p.Mode == "" {
					p.Mode = searchLiteral
				}
			}
			if strings.TrimSpace(p.Query) == "" {
				return "", fmt.Errorf("query is required")
			}
			if strings.TrimSpace(p.Path) == "" {
				p.Path = "."
			}
			resolved := ws.ResolvePath(p.Path)
			if r := runnerOf(ws); r != nil {
				if err := r.AllowPath(resolved, false); err != nil {
					return "", err
				}
			}
			if _, err := os.Stat(resolved); err != nil {
				return "", fmt.Errorf("path %s does not exist", p.Path)
			}
			if p.MaxMatches <= 0 {
				p.MaxMatches = lim.SearchMaxMatches
			}
			if p.Mode == "" {
				p.Mode = searchLiteral
			}
			switch p.Mode {
			case searchLiteral:
				return runRipgrep(ctx, ws, lim, p, true)
			case searchRegex:
				return runRipgrep(ctx, ws, lim, p, false)
			default:
				return "", fmt.Errorf("unknown mode %q: literal | regex", p.Mode)
			}
		},
	}
}

type searchInput struct {
	Query         string   `json:"query"`
	Literal       string   `json:"literal"`
	Mode          string   `json:"mode"`
	Path          string   `json:"path"`
	Globs         []string `json:"globs"`
	CaseSensitive bool     `json:"case_sensitive"`
	MaxMatches    int      `json:"max_matches"`
}

// errNoRipgrep is returned when rg is missing; runRipgrep then falls back to
// the built-in search in tool_search_fallback.go.
var errNoRipgrep = errors.New("search requires rg (ripgrep) in PATH")

// globArgs appends the caller's glob filters, skipping blanks.
func globArgs(args []string, globs []string) []string {
	for _, g := range globs {
		if g = strings.TrimSpace(g); g != "" {
			args = append(args, "-g", g)
		}
	}
	return args
}

// runRg executes ripgrep and returns its captured output. Exit status 1 is
// ripgrep's "no matches", which is a result rather than a failure, so it comes
// back as empty output and a nil error.
//
// It is kept separate from query construction so that the timeout, the output
// cap and the exit-status interpretation are decided in one place regardless
// of what is being searched for.
func runRg(parent context.Context, ws Workspace, lim Limits, args []string) (out string, truncated bool, err error) {
	ctx, cancel := context.WithTimeout(parent, lim.SearchTimeout)
	defer cancel()

	rg := rgPath()
	if rg == "" {
		return "", false, errNoRipgrep
	}
	cmd := exec.CommandContext(ctx, rg, args...)
	if dir := ws.Dir(); dir != "" {
		cmd.Dir = dir
	}
	buf := &limitBuf{limit: lim.SearchOutputBytes}
	cmd.Stdout, cmd.Stderr = buf, buf

	runErr := cmd.Run()
	captured, truncated := buf.snapshot()
	if runErr == nil {
		return strings.TrimRight(captured, "\n"), truncated, nil
	}
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		return "", false, fmt.Errorf("search timed out after %s", lim.SearchTimeout)
	case parent.Err() != nil:
		return "", false, parent.Err()
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 {
		return "", false, nil
	}
	if strings.Contains(runErr.Error(), "executable file not found") {
		return "", false, errNoRipgrep
	}
	return "", false, runErr
}

// runRipgrep serves the literal and regex modes.
func runRipgrep(parent context.Context, ws Workspace, lim Limits, p searchInput, literal bool) (string, error) {
	args := []string{"-n", "--no-heading", "--color", "never", "-g", "!.git", "--hidden"}
	if !p.CaseSensitive {
		args = append(args, "--ignore-case")
	}
	if literal {
		args = append(args, "--fixed-strings")
	}
	if p.MaxMatches > 0 {
		args = append(args, "--max-count", fmt.Sprintf("%d", p.MaxMatches))
	}
	args = globArgs(args, p.Globs)
	args = append(args, "--", p.Query, p.Path)

	out, truncated, err := runRg(parent, ws, lim, args)
	if errors.Is(err, errNoRipgrep) {
		return searchFallback(parent, ws, lim, p, literal)
	}
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "query: %s\npath: %s\n", p.Query, p.Path)
	if out == "" {
		b.WriteString("no matches")
	} else {
		b.WriteString(out)
		for _, f := range cappedFiles(out, p.MaxMatches) {
			fmt.Fprintf(&b, "\n%s: [more matches in this file not shown; narrow the pattern or read the file]", f)
		}
	}
	if truncated {
		b.WriteString("\n[output truncated]")
	}
	return b.String(), nil
}

var rgLine = regexp.MustCompile(`^(.+?):\d+:`)

// cappedFiles lists files that hit rg's --max-count, in first-seen order, so
// the model learns the list is cut instead of taking it as complete.
func cappedFiles(out string, max int) []string {
	if max <= 0 {
		return nil
	}
	counts := map[string]int{}
	var order, capped []string
	for _, line := range strings.Split(out, "\n") {
		m := rgLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if counts[m[1]] == 0 {
			order = append(order, m[1])
		}
		counts[m[1]]++
	}
	for _, f := range order {
		if counts[f] >= max {
			capped = append(capped, f)
		}
	}
	return capped
}

// The search tool falls back to a slow built-in walk when rg is missing (on
// Windows ~10 s per search over 2,000 files, 2026-12-11 profile). So the first
// time rg is missing, axon installs it with the system package manager in the
// background; searches use the fallback until rg is found.

var (
	rgMu        sync.Mutex
	rgResolved  string
	rgInstallMu sync.Once
	rgInstallOn = !testing.Testing() && os.Getenv("AXON_NO_RG_INSTALL") == ""
	// rgKnownPaths lists where package managers put rg when the running
	// process's PATH predates the install. Tests replace it.
	rgKnownPaths = defaultRgKnownPaths
)

// rgPath returns the rg binary to run, or "" when there is none.
func rgPath() string {
	rgMu.Lock()
	defer rgMu.Unlock()
	if rgResolved != "" {
		if _, err := os.Stat(rgResolved); err == nil {
			return rgResolved
		}
		rgResolved = ""
	}
	if p, err := exec.LookPath("rg"); err == nil {
		rgResolved = p
		return p
	}
	for _, p := range rgKnownPaths() {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			rgResolved = p
			return p
		}
	}
	return ""
}

func defaultRgKnownPaths() []string {
	if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			return nil
		}
		paths := []string{filepath.Join(local, "Microsoft", "WinGet", "Links", "rg.exe")}
		m, _ := filepath.Glob(filepath.Join(local, "Microsoft", "WinGet", "Packages", "BurntSushi.ripgrep*", "*", "rg.exe"))
		return append(paths, m...)
	}
	return []string{"/opt/homebrew/bin/rg", "/usr/local/bin/rg", "/usr/bin/rg", "/home/linuxbrew/.linuxbrew/bin/rg"}
}

// installRgInBackground starts one install attempt per process. It reports
// whether an attempt is enabled, so the fallback can say so.
func installRgInBackground() bool {
	if !rgInstallOn {
		return false
	}
	rgInstallMu.Do(func() {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			for _, c := range rgInstallCommands() {
				if _, err := exec.LookPath(c[0]); err != nil {
					continue
				}
				cmd := exec.CommandContext(ctx, c[0], c[1:]...)
				if cmd.Run() == nil && rgPath() != "" {
					return
				}
			}
		}()
	})
	return true
}

func rgInstallCommands() [][]string {
	switch runtime.GOOS {
	case "windows":
		return [][]string{
			{"winget", "install", "--id", "BurntSushi.ripgrep.MSVC", "-e", "--silent", "--disable-interactivity", "--accept-source-agreements", "--accept-package-agreements"},
			{"scoop", "install", "ripgrep"},
			{"choco", "install", "ripgrep", "-y"},
		}
	case "darwin":
		return [][]string{{"brew", "install", "ripgrep"}}
	}
	sudo := []string{"sudo", "-n"}
	if os.Geteuid() == 0 {
		sudo = nil
	}
	with := func(c ...string) []string { return append(append([]string{}, sudo...), c...) }
	return [][]string{
		{"brew", "install", "ripgrep"},
		with("apt-get", "install", "-y", "ripgrep"),
		with("dnf", "install", "-y", "ripgrep"),
		with("pacman", "-S", "--noconfirm", "ripgrep"),
		with("apk", "add", "ripgrep"),
		with("zypper", "--non-interactive", "install", "ripgrep"),
	}
}
