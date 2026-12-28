package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// pageTook is the longest a page had a tab busy, from being opened to its shot.
// A busy machine that is slow to start Chrome or a tab is not the page's doing.
// Without the times it is everything.
func pageTook(out string) time.Duration {
	at := map[string]time.Duration{}
	for _, m := range regexp.MustCompile(`(\w+ (?:opened|shot)) ([0-9.]+s)`).FindAllStringSubmatch(out, -1) {
		at[m[1]], _ = time.ParseDuration(m[2])
	}
	longest := time.Duration(-1)
	for what, shot := range at {
		if view, ok := strings.CutSuffix(what, " shot"); ok {
			if opened, ok := at[view+" opened"]; ok {
				longest = max(longest, shot-opened)
			}
		}
	}
	if longest < 0 {
		return time.Hour
	}
	return longest
}

func TestPageTookLeavesOutTheMachine(t *testing.T) {
	busy := `"slow":"chrome up 4.8s, phone tab 5.7s, phone opened 5.8s, phone gave up loading 10.8s, desktop tab 10.8s, desktop opened 10.8s, phone shot 11.0s, desktop gave up loading 15.8s, desktop shot 16.0s"`
	if d := pageTook(busy); d != 5200*time.Millisecond {
		t.Errorf("a busy machine: %v", d)
	}
	if d := pageTook(`"slow":"desktop opened 1.0s, desktop shot 14.0s"`); d != 13*time.Second {
		t.Errorf("a page that holds up: %v", d)
	}
	if d := pageTook(`{}`); d != time.Hour {
		t.Errorf("no times: %v", d)
	}
}

func TestScreenshotToolIsFastOnEveryPageShape(t *testing.T) {
	hang := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow.js" {
			select {
			case <-time.After(60 * time.Second):
			case <-r.Context().Done():
			}
			return
		}
		w.Write([]byte(`<html><body>hi<script src="/slow.js"></script></body></html>`))
	}))
	defer hang.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ok.html"), []byte(`<h1>ok</h1>`), 0o644)
	os.WriteFile(filepath.Join(dir, "bad.html"), []byte(`<img src="nope.png"><script>console.error("boom");undefinedFn()</script>`), 0o644)
	cases := map[string]string{
		"ok":          `{"target":"ok.html","wait_ms":100}`,
		"errors":      `{"target":"bad.html","wait_ms":100}`,
		"hanging":     `{"target":"` + hang.URL + `/","wait_ms":100}`,
		"unreachable": `{"target":"http://127.0.0.1:1/","wait_ms":100}`,
		"missing":     `{"target":"nope.html"}`,
	}
	var plain time.Duration // what this machine needs for a page without trouble
	for _, name := range []string{"ok", "errors", "hanging", "unreachable", "missing"} {
		args := cases[name]
		s := time.Now()
		out, err := ScreenshotTool(dirWS(dir), t.TempDir()).Fn(context.Background(), json.RawMessage(args))
		d := time.Since(s)
		t.Logf("%-11s %5.1fs err=%v out=%.300s", name, d.Seconds(), err, out)
		if name == "ok" {
			plain = d
		}
		if d > 10*time.Second && d > plain+7*time.Second && pageTook(out) > 7*time.Second {
			t.Errorf("%s took %v, a plain page %v; a page in trouble must not hold the agent up: %s", name, d, plain, out)
		}
		if name != "missing" && err != nil && strings.Contains(err.Error(), "Chrome did not start") {
			t.Skip(err)
		}
		if name != "missing" && err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
