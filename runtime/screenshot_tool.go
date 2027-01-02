package axon

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/runtime/internal/proctree"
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
	return Tool{Name: "screenshot", Description: "screenshot(url|path, eval?) → desktop+phone PNGs, console errors, failed requests", Schema: obj("object", props{
		"target":    strSchema("Local path (index.html or its folder) or http(s) URL"),
		"viewports": strSchema("Optional, space separated name:WxH[:mobile], e.g. \"desktop:1280x800\" or \"desktop:1280x800 phone:390x844:mobile\""),
		"wait_ms":   intSchema("Wait after load before the shot, default 1500 (raise for animations)"),
		"eval":      strSchema("Optional JS expression (or async IIFE) evaluated in the page after wait_ms; its JSON return value is included per viewport as eval"),
		"out":       strSchema("Optional output folder; omit to save in temp outside the repo so the workspace stays clean"),
	}, []string{"target"}), Fn: func(ctx context.Context, raw json.RawMessage) (string, error) {
		var a struct {
			Target, Viewports, Out, Eval string
			WaitMs                       int `json:"wait_ms"`
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return "", err
		}
		url, stop, err := pageURL(ws, a.Target)
		if err != nil {
			return "", err
		}
		defer stop()
		out, err := shotFolder(ws, a.Out)
		if err != nil {
			return "", err
		}
		views, err := parseViewports(a.Viewports)
		if err != nil {
			return "", err
		}
		return takeShots(ctx, url, out, a.Eval, shotWait(a.WaitMs), views)
	}}
}

// pageURL serves a local file or folder on a loopback port; a URL is used as it
// is. stop ends the server.
func pageURL(ws Workspace, target string) (url string, stop func(), err error) {
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		return target, func() {}, nil
	}
	p := target
	if !filepath.IsAbs(p) {
		p = filepath.Join(ws.Dir(), p)
	}
	st, err := os.Stat(p)
	if err != nil {
		return "", nil, fmt.Errorf("screenshot: %v", err)
	}
	dir, page := p, ""
	if !st.IsDir() {
		dir, page = filepath.Dir(p), filepath.Base(p)
	}
	files, done := http.FileSystem(http.Dir(dir)), func() {}
	if runnerOf(ws) != nil {
		if err := allowPath(ws, dir, false); err != nil {
			return "", nil, err
		}
		// A link inside the folder must not lead the page out of the room.
		root, err := os.OpenRoot(dir)
		if err != nil {
			return "", nil, err
		}
		files, done = http.FS(root.FS()), func() { root.Close() }
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		done()
		return "", nil, err
	}
	srv := &http.Server{Handler: http.FileServer(files)}
	go srv.Serve(ln)
	return "http://" + ln.Addr().String() + "/" + page, func() { srv.Close(); done() }, nil
}

// shotFolder is where the PNGs go. Without one asked for, each call gets a
// folder of its own: parallel calls in one second must not overwrite each
// other's desktop.png.
func shotFolder(ws Workspace, asked string) (string, error) {
	if asked != "" {
		if !filepath.IsAbs(asked) {
			asked = filepath.Join(ws.Dir(), asked)
		}
		return asked, allowPath(ws, asked, true)
	}
	root := filepath.Join(SessionConfig{}.dataDir(), "axon-shots") // kept with the sessions, not in temp: the chat shows them later
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(root, time.Now().Format("150405")+"-")
}

func parseViewports(spec string) ([]string, error) {
	views := strings.Fields(spec)
	if len(views) == 0 {
		views = defaultViews
	}
	for _, v := range views {
		m := viewportSpec.FindStringSubmatch(v)
		if m == nil {
			return nil, fmt.Errorf("screenshot: viewport %q must look like name:WxH or name:WxH:mobile, e.g. phone:390x844:mobile", v)
		}
		if w, _ := strconv.Atoi(m[1]); w < 100 || w > 4096 {
			return nil, fmt.Errorf("screenshot: viewport %q width must be 100..4096", v)
		}
		if h, _ := strconv.Atoi(m[2]); h < 100 || h > 8192 {
			return nil, fmt.Errorf("screenshot: viewport %q height must be 100..8192", v)
		}
	}
	return views, nil
}

func shotWait(ms int) int {
	if ms <= 0 {
		return 1500
	}
	return min(ms, maxShotWait)
}

func takeShots(ctx context.Context, url, out, eval string, wait int, views []string) (string, error) {
	script := filepath.Join(os.TempDir(), "axon-shot.cjs")
	if err := os.WriteFile(script, shotScript, 0o644); err != nil {
		return "", err
	}
	budget := shotBudget(wait)
	cctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	cmd := proctree.Command(cctx, "node", append([]string{script, url, out, fmt.Sprint(wait)}, views...)...)
	if eval != "" {
		cmd.Env = append(os.Environ(), "AXON_SHOT_EVAL="+eval)
	}
	errOut := &shotProgress{report: func(file string) { reportProgress(ctx, screenshotSavedPrefix+file+"]") }}
	cmd.Stderr = errOut
	res, err := cmd.Output()
	got := strings.TrimSpace(string(res))
	switch {
	case cctx.Err() == context.DeadlineExceeded && got == "":
		return "", fmt.Errorf("screenshot: %s did not finish in %s (a script stuck in a loop, or a server that never answers)", url, budget)
	case got == "":
		detail := strings.TrimSpace(errOut.text.String())
		if len(detail) > 600 {
			detail = detail[len(detail)-600:]
		}
		return "", fmt.Errorf("screenshot: no result (%v) %s", err, detail)
	case strings.HasPrefix(got, `{"error"`):
		return "", fmt.Errorf("screenshot: %s", got)
	}
	var parsed struct {
		Results []struct {
			File string `json:"file"`
		} `json:"results"`
	}
	if json.Unmarshal([]byte(got), &parsed) == nil && len(parsed.Results) > 0 && parsed.Results[0].File != "" {
		got += "\n" + screenshotSavedPrefix + parsed.Results[0].File + "]\n[image attached above — do not call view_image on it]"
	}
	return got, nil
}

// shotProgress reads the script's stderr: each "shot FILE" line is a finished
// PNG, reported the moment it is on disk; everything else is error text.
type shotProgress struct {
	report func(file string)
	line   []byte
	text   strings.Builder
}

func (p *shotProgress) Write(b []byte) (int, error) {
	p.line = append(p.line, b...)
	for {
		i := bytes.IndexByte(p.line, '\n')
		if i < 0 {
			return len(b), nil
		}
		line := strings.TrimSpace(string(p.line[:i]))
		p.line = p.line[i+1:]
		if file, ok := strings.CutPrefix(line, "shot "); ok {
			p.report(file)
		} else {
			p.text.WriteString(line + "\n")
		}
	}
}

// maxShotWait caps wait_ms; shotBudget is the whole call's time: Chrome start,
// up to 5s of loading, up to 6s for the network to go quiet, the wait, an
// 8s eval and a 15s capture, plus slack.
// A fixed 30s killed every call that asked for a long wait (25s wait + load).
const maxShotWait = 60000

func shotBudget(waitMs int) time.Duration {
	return 51*time.Second + time.Duration(waitMs)*time.Millisecond
}

var viewportSpec = regexp.MustCompile(`^[A-Za-z0-9_-]+:(\d+)x(\d+)(:mobile)?$`)
