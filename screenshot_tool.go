package axon

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// screenshot is a standard primitive: a page people look at is proven by
// screenshots in a real browser at real device sizes. Workers that wrote their
// own screenshot scripts lost most of each run to them (eval tiny-page t2:
// 5 of 7 minutes, a 56px mobile shift from --window-size clamping).

//go:embed shot.cjs
var shotScript []byte

var defaultViews = []string{"desktop:1280x800", "phone:390x844:mobile"}

// ScreenshotTool serves a local file or folder (or opens a URL) in headless
// Chrome per viewport and returns the PNG paths plus console errors, page
// exceptions and failed requests.
func ScreenshotTool(ws Workspace) Tool {
	return Tool{Name: "screenshot", Description: "Screenshot a page in real headless Chrome with true device emulation: desktop 1280x800 and phone 390x844 by default. Give a local file or folder (it is served over http for you) or a URL. Returns the PNG paths and every console error, page exception and failed request. Use it instead of writing screenshot scripts; send the PNGs to council.", Schema: obj("object", props{
		"target":    strSchema("Local path (index.html or its folder) or http(s) URL"),
		"viewports": strSchema("Optional, space separated name:WxH[:mobile], e.g. \"desktop:1280x800 phone:390x844:mobile tablet:820x1180:mobile\""),
		"wait_ms":   intSchema("Wait after load before the shot, default 1500 (raise for animations)"),
		"out":       strSchema("Optional output folder, default .axon-shots outside the repo"),
	}, []string{"target"}), Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
		var a struct {
			Target, Viewports, Out string
			WaitMs                 int `json:"wait_ms"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", err
		}
		url := a.Target
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			p := url
			if !filepath.IsAbs(p) {
				p = filepath.Join(ws.Dir(), p)
			}
			st, err := os.Stat(p)
			if err != nil {
				return "", fmt.Errorf("screenshot: %v", err)
			}
			dir, page := p, ""
			if !st.IsDir() {
				dir, page = filepath.Dir(p), filepath.Base(p)
			}
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return "", err
			}
			srv := &http.Server{Handler: http.FileServer(http.Dir(dir))}
			go srv.Serve(ln)
			defer srv.Close()
			url = "http://" + ln.Addr().String() + "/" + page
		}
		out := a.Out
		if out == "" {
			out = filepath.Join(os.TempDir(), "axon-shots", time.Now().Format("150405"))
		} else if !filepath.IsAbs(out) {
			out = filepath.Join(ws.Dir(), out)
		}
		script := filepath.Join(os.TempDir(), "axon-shot.cjs")
		if err := os.WriteFile(script, shotScript, 0o644); err != nil {
			return "", err
		}
		views := strings.Fields(a.Viewports)
		if len(views) == 0 {
			views = defaultViews
		}
		for _, v := range views {
			m := viewportSpec.FindStringSubmatch(v)
			if m == nil {
				return "", fmt.Errorf("screenshot: viewport %q must look like name:WxH or name:WxH:mobile, e.g. phone:390x844:mobile", v)
			}
			if w, _ := strconv.Atoi(m[1]); w < 100 || w > 4096 {
				return "", fmt.Errorf("screenshot: viewport %q width must be 100..4096", v)
			}
			if h, _ := strconv.Atoi(m[2]); h < 100 || h > 8192 {
				return "", fmt.Errorf("screenshot: viewport %q height must be 100..8192", v)
			}
		}
		wait := a.WaitMs
		if wait <= 0 {
			wait = 1500
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, "node", append([]string{script, url, out, fmt.Sprint(wait)}, views...)...)
		res, err := cmd.Output()
		got := strings.TrimSpace(string(res))
		switch {
		case cctx.Err() == context.DeadlineExceeded && got == "":
			return "", fmt.Errorf("screenshot: %s did not finish loading in 30s (a script stuck in a loop, or a server that never answers)", url)
		case got == "":
			detail := ""
			if ee, ok := err.(*exec.ExitError); ok {
				detail = strings.TrimSpace(string(ee.Stderr))
				if len(detail) > 600 {
					detail = detail[len(detail)-600:]
				}
			}
			return "", fmt.Errorf("screenshot: no result (%v) %s", err, detail)
		case strings.HasPrefix(got, `{"error"`):
			return "", fmt.Errorf("screenshot: %s", got)
		}
		return got, nil
	}}
}

var viewportSpec = regexp.MustCompile(`^[A-Za-z0-9_-]+:(\d+)x(\d+)(:mobile)?$`)
