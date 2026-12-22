package proof

import (
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/proctree"
)

// This file looks at a result from outside. What the agent says about its own
// work counts for nothing here: "all tests pass" is a claim, not a check.

// checkFor is how long the project's own checks may take. Later than that the
// result is told as not checked.
var checkFor = 3 * time.Minute

// claimsChange finds an agent that reports a change.
var claimsChange = regexp.MustCompile(`(?i)\b(added|changed|fixed|updated|created|implemented|removed|replaced|renamed|built|wrote|refactored|installed|is now|are now)\b`)

type verdict struct {
	status  string // "pass", "fail", "unverified", or "" when there is nothing to check
	checked string // what was looked at, in a few words
}

// check decides what is known about a turn's result. page is what opening its
// page showed.
func (c *Collector) check(ctx context.Context, dir string, t control.Turn, page verdict) verdict {
	if page.status == "fail" {
		return page
	}
	if t.Known && len(t.Files) == 0 {
		if claimsChange.MatchString(t.Reply) {
			return verdict{"unverified", control.NothingChanged}
		}
		return verdict{}
	}
	if dir != "" && c.RunChecks {
		if tests := runChecks(ctx, dir, t.Hurry); tests.status == "fail" || tests.status == "pass" {
			if page.status == "pass" && tests.status == "pass" {
				tests.checked += ", and the page opens"
			}
			return tests
		} else if page.status == "" && tests.status != "" {
			return tests
		}
	}
	if page.status != "" {
		return page
	}
	if t.Known {
		return verdict{"unverified", "nothing here can be checked by itself"}
	}
	return verdict{}
}

// checksOf is the command that checks a project, as the project itself says.
func checksOf(dir string) []string {
	has := func(name string) bool { _, err := os.Stat(filepath.Join(dir, name)); return err == nil }
	switch {
	case has("go.mod"):
		return []string{"go", "test", "./..."}
	case has("package.json") && has("node_modules"):
		var p struct {
			Scripts map[string]string `json:"scripts"`
		}
		b, _ := os.ReadFile(filepath.Join(dir, "package.json"))
		_ = json.Unmarshal(b, &p)
		if s := p.Scripts["test"]; s == "" || strings.Contains(s, "no test specified") || strings.Contains(s, "--watch") {
			return nil
		}
		for lock, tool := range map[string]string{"pnpm-lock.yaml": "pnpm", "yarn.lock": "yarn", "bun.lock": "bun", "bun.lockb": "bun"} {
			if has(lock) {
				return []string{tool, "run", "test"}
			}
		}
		return []string{"npm", "test", "--silent"}
	case has("Cargo.toml"):
		return []string{"cargo", "test", "--quiet"}
	case has("pytest.ini"), has("conftest.py"), has("tests/conftest.py"), has("pyproject.toml") && has("tests"):
		for _, py := range []string{".venv/bin/python", ".venv/Scripts/python.exe", "venv/bin/python"} {
			if has(py) {
				return []string{filepath.Join(dir, filepath.FromSlash(py)), "-m", "pytest", "-q"}
			}
		}
		return []string{"python3", "-m", "pytest", "-q"}
	}
	return nil
}

// notRun is how a checker says that it never got to check anything.
var notRun = regexp.MustCompile(`(?i)No module named|command not found|is not recognized|collected 0 items|no tests ran|\[no test files\]|no required module provides`)

func runChecks(ctx context.Context, dir string, hurry <-chan struct{}) verdict {
	args := checksOf(dir)
	if len(args) == 0 {
		return verdict{}
	}
	exe, err := exec.LookPath(args[0])
	if err != nil {
		return verdict{"unverified", args[0] + " is not installed here"}
	}
	ctx, cancel := context.WithTimeout(ctx, checkFor)
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-hurry:
			cancel()
		case <-done:
		}
	}()
	cmd := proctree.Command(ctx, exe, args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CI=1", "NO_COLOR=1") // CI: run once, never wait for a key
	out, err := cmd.CombinedOutput()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	name := strings.Join(append([]string{strings.TrimSuffix(filepath.Base(args[0]), ".exe")}, args[1:]...), " ")
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return verdict{"unverified", "its checks took too long"}
	case err == nil && notRun.Match(out) && !strings.Contains(string(out), "ok  "):
		return verdict{"unverified", "it has no tests"}
	case err == nil:
		return verdict{"pass", name + " passes"}
	case !errors.As(err, &exit), notRun.Match(out) && !strings.Contains(string(out), "FAIL"):
		return verdict{"unverified", "its checks could not run"}
	}
	return verdict{"fail", name + " fails: " + lastWords(string(out))}
}

// lastWords is the end of a checker's output, where it says what is wrong.
func lastWords(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	s := strings.Join(lines, "\n")
	if len(s) > 1200 {
		s = strings.ToValidUTF8(s[len(s)-1200:], "")
	}
	return s
}

// checkPage opens a page the way a visitor does. shots are its pictures.
func checkPage(ctx context.Context, url string, shots []ShotResult) verdict {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return verdict{}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return verdict{"fail", "the page does not open"}
	}
	res.Body.Close()
	if res.StatusCode >= 400 {
		return verdict{"fail", "the page answers with an error (" + res.Status + ")"}
	}
	for _, s := range shots {
		if empty(s.PNGPath) {
			return verdict{"fail", "the page is empty"}
		}
	}
	if len(shots) == 0 {
		return verdict{} // it answers, but nobody saw it
	}
	return verdict{"pass", "the page opens"}
}

// empty reports a picture that is one colour all over.
func empty(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		return false
	}
	b := img.Bounds()
	r0, g0, b0, _ := img.At(b.Min.X, b.Min.Y).RGBA()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if r, g, bl, _ := img.At(x, y).RGBA(); r != r0 || g != g0 || bl != b0 {
				return false
			}
		}
	}
	return true
}
