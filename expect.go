package axon

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// Expectations the runtime holds itself to on every run. A miss is shown as
// an info event (so it lands in the trace and timemap) and goes into the
// lesson brother writes after the run, so the next run is told how to avoid
// it. The same numbers drive scripts/eval/observe.py from outside.
const (
	expectToolMax   = 5 * time.Second  // a non-thinking, non-check tool call
	expectCheckMax  = 20 * time.Second // build/test commands (e.g. go test on Windows)
	expectJudgeMax  = 0.4              // share of the turn spent waiting on judges
	expectAfterPass = 3                // tool calls after the last passing check
)

type runWatch struct {
	mu         sync.Mutex
	start      time.Time
	judge      time.Duration
	judges     int // judge calls; the first (the spec) is planned overhead
	slow       []string
	rechecks   int
	afterPass  int
	passed     bool
	edited     bool
	lastPass   map[string]bool // check command -> passed with no edit since
	warned     bool
	brotherOff bool // brother hard-failed this run: the bridge is down, stop waiting on it
}

// liveNote nudges once, as it happens, when the run keeps going after its
// checks passed: the low-confidence loop of verify, re-verify, polish.
func (w *runWatch) liveNote() string {
	return "" // the agent decides when it is done
}

func (w *runWatch) liveNoteOld() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.passed || w.afterPass <= expectAfterPass || w.warned {
		return ""
	}
	w.warned = true
	return fmt.Sprintf("\n[runtime note: your checks passed %d calls ago and nothing has changed since. If every acceptance criterion has a passing test, stop and report now. If one has no test yet, write that test, and only that.]", w.afterPass)
}

// brotherDown reports whether brother already failed after its own retries in
// this run. Another call would wait minutes on the same broken bridge.
func (w *runWatch) brotherDown() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.brotherOff
}

func (w *runWatch) reset() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.start, w.judge, w.judges, w.slow, w.rechecks = time.Now(), 0, 0, nil, 0
	w.afterPass, w.passed, w.edited, w.lastPass, w.warned, w.brotherOff = 0, false, false, map[string]bool{}, false, false
}

// observe records one finished tool call.
func (w *runWatch) observe(name string, input json.RawMessage, out string, failed bool, d time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lastPass == nil {
		w.start, w.lastPass = time.Now().Add(-d), map[string]bool{}
	}
	if isBrotherTool(name) || isCouncilTool(name) {
		w.judge += d
		w.judges++
		if isBrotherTool(name) && (failed || strings.Contains(out, "HARD FAIL")) {
			w.brotherOff = true
		}
		return
	}
	// Only mark brother down when delegate_file actually failed to reach brother,
	// not on local input/guard refusals or a single slow-generation timeout.
	if name == toolDelegate && (strings.Contains(out, "HARD FAIL") || (strings.Contains(out, "brother did not answer") && !strings.Contains(out, "context deadline exceeded"))) {
		w.brotherOff = true
	}
	limit := expectToolMax
	if name == toolExec {
		var a map[string]any
		if json.Unmarshal(input, &a) == nil && isCheckCommand(argString(a, "command")) {
			limit = expectCheckMax
		}
	}
	if d > limit && !isThinkingTool(name) {
		w.slow = append(w.slow, fmt.Sprintf("%s %s %.0fs", name, short(callLabel(input), 50), d.Seconds()))
	}
	if w.passed {
		w.afterPass++
	}
	if isWriteTool(name) {
		w.edited, w.lastPass = true, map[string]bool{}
		w.passed, w.afterPass, w.warned = false, 0, false
		return
	}
	if name != toolExec {
		return
	}
	var args map[string]any
	_ = json.Unmarshal(input, &args)
	cmd := strings.TrimSpace(argString(args, "command"))
	if !isCheckCommand(cmd) {
		return
	}
	if w.lastPass[cmd] {
		w.rechecks++
	}
	if !failed && execExitCode(out) == 0 {
		w.lastPass[cmd] = true
		if w.edited && !w.passed {
			w.passed, w.afterPass = true, 0
		}
	}
}

// misses lists the expectations this run broke, plainly enough to act on.
func (w *runWatch) misses() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var m []string
	if n := len(w.slow); n > 0 {
		m = append(m, fmt.Sprintf("%d tool call(s) took over %s without thinking (%s)", n, expectToolMax, strings.Join(w.slow[:min(n, 3)], "; ")))
	}
	if total := time.Since(w.start); total > time.Minute && w.judges > 1 && float64(w.judge) > expectJudgeMax*float64(total) {
		m = append(m, fmt.Sprintf("%.0f%% of the run waited on brother/council (%s of %s)", 100*float64(w.judge)/float64(total), w.judge.Round(time.Second), total.Round(time.Second)))
	}
	if w.rechecks > 0 {
		m = append(m, fmt.Sprintf("re-ran a passing check %d time(s) with no edit in between", w.rechecks))
	}
	if w.passed && w.afterPass > expectAfterPass {
		m = append(m, fmt.Sprintf("kept going for %d tool calls after the checks passed", w.afterPass))
	}
	return m
}

func isThinkingTool(name string) bool {
	n := strings.ToLower(name)
	for _, k := range []string{"mentor", "judge", "delegate", "task", "explore", "ask_", "subagent", "agent"} {
		if strings.Contains(n, k) {
			return true
		}
	}
	return false
}

func callLabel(input json.RawMessage) string {
	var args map[string]any
	_ = json.Unmarshal(input, &args)
	for _, k := range []string{"command", "path", "url", "pattern"} {
		if s := argString(args, k); s != "" {
			return strings.Join(strings.Fields(s), " ")
		}
	}
	return ""
}

func short(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
