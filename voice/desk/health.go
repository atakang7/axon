package desk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// PortStatus reports whether a TCP host:port is currently listening.
type PortStatus struct {
	Address   string `json:"address"`
	Reachable bool   `json:"reachable"`
	LatencyMs int64  `json:"latency_ms,omitempty"`
}

// CheckPort probes TCP reachability on host:port (defaults host to 127.0.0.1).
func CheckPort(addr string, timeout time.Duration) PortStatus {
	addr = strings.TrimSpace(addr)
	if !strings.Contains(addr, ":") {
		addr = "127.0.0.1:" + addr
	} else if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	if timeout <= 0 {
		timeout = 1200 * time.Millisecond
	}
	t0 := time.Now()
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return PortStatus{Address: addr, Reachable: false}
	}
	_ = conn.Close()
	return PortStatus{
		Address:   addr,
		Reachable: true,
		LatencyMs: time.Since(t0).Milliseconds(),
	}
}

// destructiveCmdRe finds commands that delete a lot, wipe a disk, throw away
// work in git or turn the machine off.
var destructiveCmdRe = regexp.MustCompile(`(?i)` + strings.Join([]string{
	`\b(rm|ri|remove-item|del|erase|rd|rmdir)\b[^\n;|&]*\s(-\w*[rf]\w*|--recursive|--force|/s)\b`,
	`\bformat(\.com)?\s+[a-z]:`,
	`\b(format-volume|clear-disk|remove-partition|diskpart|mkfs)\b`,
	`\bdd\s[^\n;|&]*\bof=`,
	`\b(stop-computer|restart-computer|shutdown|reboot|poweroff)\b`,
	`\breg\s+delete\b`,
	`\bgit\b[^\n;|&]*\sreset\b[^\n;|&]*\s--hard\b`,
	`\bgit\b[^\n;|&]*\sclean\b[^\n;|&]*\s(-\w*f|--force)`,
	`\bgit\b[^\n;|&]*\spush\b[^\n;|&]*\s(-\w*f\w*|--force|--delete|--mirror)\b`,
}, "|"))

// IsDestructiveCommand flags high-risk destructive shell commands so Voice
// refuses unconfirmed wipes/reboots while running safe inspection & control freely.
func IsDestructiveCommand(cmd string) bool {
	return destructiveCmdRe.MatchString(cmd)
}

// ExecResult holds the bounded output of QuickExec.
type ExecResult struct {
	ExitCode int    `json:"exit_code"`
	Output   string `json:"output"`
	Duration string `json:"duration"`
}

// quickLimit is how long QuickExec lets a command run.
var quickLimit = 12 * time.Second

// QuickExec runs a fast bounded (<12s) shell command for direct PC inspection
// or light automation, blocking destructive commands unless confirmed=true.
func QuickExec(ctx context.Context, command string, cwd string, confirmed bool) (ExecResult, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return ExecResult{}, errors.New("command is required")
	}
	if !confirmed && IsDestructiveCommand(command) {
		return ExecResult{}, errors.New("blocked destructive command (ask the user for explicit confirmation first, then pass confirmed=true)")
	}
	cctx, cancel := context.WithTimeout(ctx, quickLimit)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(cctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", command)
	} else {
		cmd = exec.CommandContext(cctx, "sh", "-c", command)
	}
	if strings.TrimSpace(cwd) != "" {
		cmd.Dir = strings.TrimSpace(cwd)
	}
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	cmd.WaitDelay = time.Second // a child that lives on must not hold us

	t0 := time.Now()
	err := cmd.Run()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		// The limit comes first: a killed command also looks like one that failed.
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return ExecResult{ExitCode: -1, Output: clipOut(buf.String()), Duration: time.Since(t0).Round(time.Millisecond).String()}, fmt.Errorf("command exceeded %s quick_exec limit — delegate long tasks to a fleet agent instead", quickLimit)
		} else if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			return ExecResult{ExitCode: -1, Output: err.Error()}, err
		}
	}
	return ExecResult{
		ExitCode: code,
		Output:   clipOut(buf.String()),
		Duration: time.Since(t0).Round(time.Millisecond).String(),
	}, nil
}

func clipOut(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 4000 {
		return strings.ToValidUTF8(s[:4000], "") + "\n…(truncated)"
	}
	return s
}

// ActiveTimer describes a live countdown reminder managed by TimerManager.
type ActiveTimer struct {
	ID      string    `json:"id"`
	Label   string    `json:"label"`
	FiresAt time.Time `json:"fires_at"`
}

// TimerManager lets Voice set, list, and cancel spoken timers/reminders
// (e.g. "let's chill for 10 minutes").
type TimerManager struct {
	onFire TimerAlertFunc
	seq    atomic.Int64
	mu     sync.Mutex
	timers map[string]*timerEntry
}

type timerEntry struct {
	info ActiveTimer
	stop *time.Timer
}

func NewTimerManager(onFire TimerAlertFunc) *TimerManager {
	return &TimerManager{
		onFire: onFire,
		timers: map[string]*timerEntry{},
	}
}

func (tm *TimerManager) Set(duration time.Duration, label string) (ActiveTimer, error) {
	if duration <= 0 {
		return ActiveTimer{}, errors.New("duration must be positive")
	}
	label = strings.TrimSpace(label)
	if label == "" {
		label = "timer"
	}
	id := fmt.Sprintf("timer-%d", tm.seq.Add(1))
	info := ActiveTimer{
		ID:      id,
		Label:   label,
		FiresAt: time.Now().Add(duration),
	}
	tm.mu.Lock()
	t := time.AfterFunc(duration, func() {
		tm.mu.Lock()
		delete(tm.timers, id)
		tm.mu.Unlock()
		if tm.onFire != nil {
			tm.onFire(label, duration)
		}
	})
	tm.timers[id] = &timerEntry{info: info, stop: t}
	tm.mu.Unlock()
	return info, nil
}

// Cancel stops the timers meant: by ID, by what they are for ("the pasta
// timer"), or all of them.
func (tm *TimerManager) Cancel(idOrAll string) int {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if idOrAll == "" || strings.EqualFold(idOrAll, "all") {
		n := len(tm.timers)
		for k, e := range tm.timers {
			e.stop.Stop()
			delete(tm.timers, k)
		}
		return n
	}
	if e, ok := tm.timers[idOrAll]; ok {
		e.stop.Stop()
		delete(tm.timers, idOrAll)
		return 1
	}
	n, want := 0, timerName(idOrAll)
	for k, e := range tm.timers {
		if timerName(e.info.Label) == want {
			e.stop.Stop()
			delete(tm.timers, k)
			n++
		}
	}
	return n
}

// timerName is a label without the words people add when they speak.
func timerName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "the "), " timer"))
}

// List is every running timer, the next to finish first.
func (tm *TimerManager) List() []ActiveTimer {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	out := make([]ActiveTimer, 0, len(tm.timers))
	for _, e := range tm.timers {
		out = append(out, e.info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].FiresAt.Before(out[j].FiresAt) })
	return out
}
