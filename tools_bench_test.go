package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/tools"
)

// TestToolBench runs every default tool 10 times on a heavy workspace
// (2,000 files, 40 MB) and prints the average. Opt in: AXON_TOOLBENCH=1.
func TestToolBench(t *testing.T) {
	if os.Getenv("AXON_TOOLBENCH") == "" {
		t.Skip("set AXON_TOOLBENCH=1")
	}
	sess := newTestSession(t)
	dir := t.TempDir()
	sess.Cwd = dir
	line := strings.Repeat("func handler(w http.ResponseWriter, r *http.Request) { log.Println(r.URL) }\n", 260)
	for i := 0; i < 2000; i++ {
		p := filepath.Join(dir, fmt.Sprintf("pkg%02d/sub%d/file%04d.go", i%40, i%5, i))
		os.MkdirAll(filepath.Dir(p), 0o755)
		body := line
		if i%97 == 0 {
			body += "// NEEDLE_TOKEN here\n"
		}
		os.WriteFile(p, []byte(body), 0o644)
	}
	big := strings.Repeat("row,alpha,beta,gamma,delta,epsilon,zeta,eta,theta\n", 100000) // ~5 MB
	os.WriteFile(filepath.Join(dir, "big.csv"), []byte(big+"MARKER_END\n"), 0o644)
	// A 1600x1600 noisy PNG (~7 MB) so view_image does real work.
	img := image.NewRGBA(image.Rect(0, 0, 1600, 1600))
	for y := 0; y < 1600; y++ {
		for x := 0; x < 1600; x++ {
			img.Set(x, y, color.RGBA{uint8(x * y), uint8(x ^ y), uint8(x + y*7), 255})
		}
	}
	if f, err := os.Create(filepath.Join(dir, "shot.png")); err == nil {
		png.Encode(f, img)
		f.Close()
	}

	shells := tools.NewBackgroundShellsAt(filepath.Join(t.TempDir(), "bg"))
	tools := map[string]Tool{}
	for _, tl := range builtinTools(sess, shells, DefaultLimits(), nil) {
		tools[tl.Name] = tl
	}
	times := map[string][]time.Duration{}
	call := func(name, args string) string {
		tl, ok := tools[name]
		if !ok {
			t.Fatalf("%s missing", name)
		}
		s := time.Now()
		out, err := tl.Fn(context.Background(), json.RawMessage(args))
		times[name] = append(times[name], time.Since(s))
		if err != nil {
			t.Logf("%s err: %v", name, err)
		}
		return out
	}
	mb := strings.Repeat("x", 1<<20)
	shellID := regexp.MustCompile(`shell_id:\s*(\S+)`)
	for i := 0; i < 10; i++ {
		call("read_file", `{"path":"big.csv"}`)
		call("view_image", `{"path":"shot.png"}`)
		call("read_file", fmt.Sprintf(`{"path":"pkg%02d/sub%d/file%04d.go"}`, i%40, i%5, i))
		call("write_file", fmt.Sprintf(`{"path":"out/w%d.txt","content":"%s"}`, i, mb))
		call("edit", fmt.Sprintf(`{"path":"out/w%d.txt","old_string":"%s","new_string":"y"}`, i, strings.Repeat("x", 1<<20)))
		call("grep", `{"pattern":"NEEDLE_TOKEN"}`)
		call("glob", `{"pattern":"**/*.go"}`)
		call("bash", `{"command":"find . -name '*.go' | xargs cat | wc -l"}`)
		bg := call("bash", `{"command":"echo started; sleep 30","run_in_background":true}`)
		if m := shellID.FindStringSubmatch(bg); m != nil {
			call("bash_output", `{"shell_id":"`+m[1]+`"}`)
			call("kill_shell", `{"shell_id":"`+m[1]+`"}`)
		}
		todos := make([]string, 40)
		for k := range todos {
			todos[k] = fmt.Sprintf(`{"content":"step %d of the plan","status":"pending"}`, k)
		}
		call("todo_write", `{"todos":[`+strings.Join(todos, ",")+`]}`)
	}
	names := make([]string, 0, len(times))
	for n := range times {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		var sum, max time.Duration
		for _, d := range times[n] {
			sum += d
			if d > max {
				max = d
			}
		}
		fmt.Printf("BENCH %-12s n=%2d avg=%7.3fs max=%7.3fs\n", n, len(times[n]), (sum / time.Duration(len(times[n]))).Seconds(), max.Seconds())
	}
}
