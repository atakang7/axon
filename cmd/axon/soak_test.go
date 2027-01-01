package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
	"github.com/atakang7/axon/v2/daemon/control"
)

var (
	soakWant  = regexp.MustCompile(`want p(\d+)x`)
	soakOrder = regexp.MustCompile(`(?:want|change) p(\d+)x(\d+)`)
)

// soakAgents plays the model of every agent. An order is "want p3x7" or
// "change p3x8": project 3, order number 7 or 8.
func soakAgents(root string) func(int, map[string]any) []string {
	return func(_ int, body map[string]any) []string {
		raw, _ := json.Marshal(body["messages"])
		all := string(raw)
		// The newest order is at the end; searching it all would time this model.
		orders := soakOrder.FindAllStringSubmatch(all[max(0, len(all)-4000):], -1)
		if len(orders) == 0 {
			orders = soakOrder.FindAllStringSubmatch(all, -1)
		}
		if body["tools"] == nil || len(orders) == 0 {
			return []string{hosttest.TextChunk("Page"), hosttest.UsageChunk(5, 5)}
		}
		o := orders[len(orders)-1]
		if strings.Contains(all, `"tool_call_id":"w-`+o[2]+`"`) {
			knows := "done"
			if !soakWant.MatchString(all) {
				knows = "forgot"
				if dir := os.Getenv("AXON_SOAK_DUMP"); dir != "" {
					_ = os.WriteFile(filepath.Join(dir, "forgot-"+o[2]+".json"), raw, 0o600)
				}
			}
			return []string{hosttest.TextChunk(fmt.Sprintf("Order %s is %s.", o[2], knows)), hosttest.UsageChunk(5, 5)}
		}
		args, _ := json.Marshal(map[string]string{"path": filepath.Join(root, "p"+o[1], "out.txt"), "content": o[2]})
		return []string{hosttest.ToolChunk("w-"+o[2], "write_file", string(args)), hosttest.UsageChunk(5, 5)}
	}
}

// memoryOf is a process's memory in MB, or 0 when it can't be told.
func memoryOf(pid int) int {
	if runtime.GOOS == "windows" {
		out, _ := exec.Command(`C:\Windows\System32\tasklist.exe`, "/FI", fmt.Sprintf("PID eq %d", pid), "/FO", "CSV", "/NH").Output()
		f := strings.Split(string(out), `","`)
		digits := regexp.MustCompile(`\D`).ReplaceAllString(f[len(f)-1], "")
		kb, _ := strconv.Atoi(digits)
		return kb / 1024
	}
	b, _ := os.ReadFile(fmt.Sprintf("/proc/%d/statm", pid))
	if f := strings.Fields(string(b)); len(f) > 1 {
		pages, _ := strconv.Atoi(f[1])
		return pages * os.Getpagesize() >> 20
	}
	return 0
}

func (p *axonEnvProcess) daemonPID() int {
	files, _ := os.ReadDir(p.pids)
	for _, f := range files {
		if child, _ := os.ReadFile(filepath.Join(p.pids, f.Name())); string(child) == "1" {
			pid, _ := strconv.Atoi(f.Name())
			return pid
		}
	}
	return 0
}

// A long day of use: requests, corrections to old results, several at once,
// and crashes. AXON_SOAK says how long, for example 10m.
func TestSoakALongDay(t *testing.T) {
	long, _ := time.ParseDuration(os.Getenv("AXON_SOAK"))
	if long == 0 {
		t.Skip("set AXON_SOAK to run it")
	}
	e := hosttest.New(t)
	e.LLM.Reply = soakAgents(e.Work)
	e.WriteFile(t, filepath.Join(e.UserDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_TEST_NO_CALL_LIMIT", "1")
	t.Setenv("AXON_OPENROUTER_URL", e.LLM.Srv.URL)
	d := startAxonEnv(t, e.Work)
	user := d.user(t)

	projects, crashOnce := 8, 25 // AXON_SOAK_PROJECTS=1 ages one agent fast; AXON_SOAK_CRASH=0 never crashes
	if n, err := strconv.Atoi(os.Getenv("AXON_SOAK_PROJECTS")); err == nil {
		projects = n
	}
	if n, err := strconv.Atoi(os.Getenv("AXON_SOAK_CRASH")); err == nil {
		crashOnce = n
	}
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	rnd := rand.New(rand.NewPCG(seed, 1))
	results := map[int]control.FleetEvent{} // the last result of each project
	told := map[string]int{}
	var seen []string
	var took []time.Duration
	order, crashes := 0, 0
	done := regexp.MustCompile(`Order (\d+) is (\w+)`)

	for began := time.Now(); time.Since(began) < long; {
		waiting := map[string]int{}
		start := time.Now()
		for _, p := range rnd.Perm(projects)[:1+rnd.IntN(min(3, projects))] {
			order++
			if r, ok := results[p]; ok {
				user.answers(t, r, fmt.Sprintf("change p%dx%d", p, order))
			} else {
				_ = os.MkdirAll(filepath.Join(e.Work, fmt.Sprintf("p%d", p)), 0o755)
				user.asks(t, fmt.Sprintf("p%d", p), fmt.Sprintf("want p%dx%d", p, order))
			}
			waiting[strconv.Itoa(order)] = p
		}
		// Ticks, not a deadline: a PC that slept meanwhile gives one, not all.
		awake, silent := time.NewTicker(time.Second), 0
		for len(waiting) > 0 {
			select {
			case l := <-user.seen:
				ev, ok := eventIn(l)
				if !ok || ev.Kind != control.EventTurnDone {
					continue
				}
				silent = 0
				seen = append(seen, ev.Summary)
				m := done.FindStringSubmatch(ev.Summary)
				if m == nil {
					continue
				}
				if told[m[1]]++; told[m[1]] > 1 {
					t.Errorf("order %s was told %d times", m[1], told[m[1]])
				}
				if m[2] != "done" {
					t.Errorf("order %s: the agent forgot its work", m[1])
				}
				p, ok := waiting[m[1]]
				if !ok {
					continue
				}
				if b, _ := os.ReadFile(filepath.Join(e.Work, fmt.Sprintf("p%d", p), "out.txt")); string(b) != m[1] {
					t.Errorf("order %s: the file says %q", m[1], b)
				}
				results[p] = ev
				took = append(took, time.Since(start))
				delete(waiting, m[1])
			case <-awake.C:
				if silent++; silent < 30 {
					continue
				}
				t.Fatalf("after %d orders and %d crashes, never heard of %v; the user last heard %q; agents %+v", order, crashes, waiting, seen[max(0, len(seen)-12):], d.agents(t))
			}
		}
		awake.Stop()
		if order%20 < 2 {
			t.Logf("%s: %d orders, daemon %d MB", time.Since(began).Round(time.Second), order, memoryOf(d.daemonPID()))
		}
		if crashOnce > 0 && rnd.IntN(crashOnce) == 0 {
			crashes++
			d.killDaemon()
			time.Sleep(200 * time.Millisecond)
			d.wait(t)
			user = d.user(t)
		}
	}
	if as := d.agents(t); len(as) > projects {
		t.Errorf("%d agents for %d projects", len(as), projects)
	}
	half := len(took) / 2
	for i, part := range [][]time.Duration{took[:half], took[half:]} {
		s := slices.Sorted(slices.Values(part))
		if len(s) > 0 {
			t.Logf("half %d: %d orders, middle %v, slowest 5%% from %v, worst %v", i+1, len(s), s[len(s)/2], s[len(s)*95/100], s[len(s)-1])
		}
	}
	t.Logf("%d orders, %d crashes, daemon %d MB", order, crashes, memoryOf(d.daemonPID()))
}
