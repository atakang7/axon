package axon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
		out, err := ScreenshotTool(dirWS(dir)).Fn(context.Background(), json.RawMessage(args))
		d := time.Since(s)
		t.Logf("%-11s %5.1fs err=%v out=%.300s", name, d.Seconds(), err, out)
		if name == "ok" {
			plain = d
		}
		if d > 10*time.Second && d > plain+7*time.Second {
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
