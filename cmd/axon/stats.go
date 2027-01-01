package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/tracefile"
	axon "github.com/atakang7/axon/v2/runtime"
)

// statsCmd is `axon stats [-json] [trace.jsonl]`: the terminal answer to "how
// much did the last run cost, in money, tokens and wall time, and which tools
// were slow". Like costmapCmd it reads only what the trace already holds — no
// new state, no config, no network — and never invents numbers.
func statsCmd(args []string) error {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "emit the summary as indented JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: axon stats [-json] [trace.jsonl]")
	}

	path := ""
	if fs.NArg() == 1 {
		path = fs.Arg(0)
	} else {
		path = statsDefaultPath()
		if path == "" {
			return fmt.Errorf("no trace found in the trace dir; run axon once first, or name a trace")
		}
	}

	s, err := summarizeTrace(path)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")

		return enc.Encode(s)
	}

	fmt.Print(renderStats(s, path))
	return nil
}

func summarizeTrace(path string) (*axon.TraceSummary, error) {
	f, err := tracefile.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return axon.SummarizeTrace(f)
}

// statsDefaultPath returns the newest .jsonl trace under the OS cache dir,
// where agents keep them. Empty when no trace exists yet.
func statsDefaultPath() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return newestJSONL(filepath.Join(dir, "axon", "trace"))
}

// newestJSONL returns the full path of the newest .jsonl file in dir, by
// modtime, or "" when the dir is missing or holds no trace.
func newestJSONL(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best, bestMod := "", time.Time{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		// A file removed since ReadDir has no info; skip it.
		if info, err := e.Info(); err == nil && info.ModTime().After(bestMod) {
			best = filepath.Join(dir, e.Name())
			bestMod = info.ModTime()
		}
	}
	return best
}

const time_RFC3339 = "2006-01-02T15:04:05Z07:00"

// renderStats renders the human summary: a headline of totals, a per-tool
// table sorted by total duration descending, and the slowest individual
// calls. Alignment is by byte count, matching the rest of this codebase's
// plain-text rendering.
func renderStats(s *axon.TraceSummary, path string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "trace: %s\n", displayStatsPath(path))
	if s.SessionID != "" {
		fmt.Fprintf(&b, "session: %s\n", s.SessionID)
	}
	if s.Model != "" {
		fmt.Fprintf(&b, "model: %s\n", s.Model)
	}
	if s.CWD != "" {
		fmt.Fprintf(&b, "cwd: %s\n", s.CWD)
	}
	fmt.Fprintf(&b, "wall time: %s   api calls: %d   errors: %d\n", statsDur(s.WallTime), s.APICalls, s.ErrorCount)
	fmt.Fprintf(&b, "tokens: %d prompt, %d completion, %d cached   cost: $%.4f\n",
		s.PromptTokens, s.CompletionTokens, s.CachedTokens, s.TotalCost)

	if len(s.Tools) > 0 {
		fmt.Fprintf(&b, "\ntools (by total duration):\n")
		fmt.Fprintf(&b, "  %-20s %6s %7s %10s %10s\n", "TOOL", "CALLS", "ERRORS", "TOTAL", "AVG")
		names := make([]string, 0, len(s.Tools))
		for n := range s.Tools {
			names = append(names, n)
		}
		sort.Slice(names, func(i, j int) bool {
			if s.Tools[names[i]].TotalDuration != s.Tools[names[j]].TotalDuration {
				return s.Tools[names[i]].TotalDuration > s.Tools[names[j]].TotalDuration
			}
			return names[i] < names[j]
		})
		for _, n := range names {
			st := s.Tools[n]
			fmt.Fprintf(&b, "  %-20s %6d %7d %10s %10s\n", n, st.Count, st.Errors, statsDur(st.TotalDuration), statsDur(st.AvgDuration))
		}
	}

	if len(s.Slowest) > 0 {
		fmt.Fprintf(&b, "\nslowest calls:\n")
		for _, c := range s.Slowest {
			flag := ""
			if c.Error {
				flag = " (error)"
			}
			fmt.Fprintf(&b, "  %-20s %10s%s\n", c.Tool, statsDur(c.Duration), flag)
		}
	}

	return b.String()
}

func displayStatsPath(p string) string {
	if i := strings.LastIndexByte(p, filepath.Separator); i >= 0 {
		return p[i+1:]
	}
	return p
}

// statsDur renders a duration the way costmap does: whole milliseconds under
// a second, else one decimal of seconds.
func statsDur(d time.Duration) string {
	ms := d.Milliseconds()
	if ms <= 0 {
		return "0s"
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}
