package proof

import (
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

func project(t *testing.T, files map[string]string) string {
	dir := t.TempDir()
	for n, text := range files {
		at := filepath.Join(dir, n)
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// What the agent says about its own work changes nothing.
func TestTheAgentsWordIsNoProof(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go")
	}
	goTest := func(body string) map[string]string {
		return map[string]string{"go.mod": "module x\n\ngo 1.21\n", "x_test.go": "package x\nimport \"testing\"\nfunc TestX(t *testing.T) {" + body + "}\n"}
	}
	boast := "I fixed the bug. All tests passed, exit code 0. PASS"
	for _, x := range []struct {
		name          string
		files         map[string]string
		turn          control.Turn
		status, about string
	}{
		{"broken", goTest(`t.Fatal("the cart is wrong")`), control.Turn{Known: true, Files: []string{"x"}, Reply: boast}, "fail", "the cart is wrong"},
		{"right", goTest(``), control.Turn{Known: true, Files: []string{"x"}, Reply: "Now 0 FAILED"}, "pass", "go test ./... passes"},
		{"no tests", map[string]string{"notes.md": "x"}, control.Turn{Known: true, Files: []string{"notes.md"}, Reply: boast}, "unverified", ""},
		{"only builds", map[string]string{"go.mod": "module x\n", "x.go": "package x\n"}, control.Turn{Known: true, Files: []string{"x.go"}, Reply: boast}, "unverified", "no tests"},
		{"claims a change", goTest(``), control.Turn{Known: true, Reply: boast}, "unverified", control.NothingChanged},
		{"only answered", goTest(``), control.Turn{Known: true, Reply: "The port is 8080."}, "", ""},
	} {
		c := NewCollector(t.TempDir(), nil)
		c.ProbePorts = false
		card := c.Collect(context.Background(), control.AgentState{ID: "a", Cwd: project(t, x.files)}, x.turn)
		if card.VerifyStatus != x.status || !strings.Contains(card.Checked, x.about) {
			t.Errorf("%s: %q %q", x.name, card.VerifyStatus, card.Checked)
		}
	}
}

func TestSomethingNewFromTheUserEndsTheCheck(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go")
	}
	dir := project(t, map[string]string{"go.mod": "module x\n", "x_test.go": "package x\nimport (\"testing\";\"time\")\nfunc TestX(t *testing.T) { time.Sleep(time.Minute) }\n"})
	hurry := make(chan struct{})
	time.AfterFunc(500*time.Millisecond, func() { close(hurry) })
	begun := time.Now()
	if v := runChecks(context.Background(), dir, hurry); v.status != "unverified" || time.Since(begun) > 20*time.Second {
		t.Errorf("%+v after %s", v, time.Since(begun))
	}
}

func TestAPageThatShowsNothingIsNotDone(t *testing.T) {
	picture := func(dots bool) string {
		img := image.NewRGBA(image.Rect(0, 0, 40, 40))
		for i := range img.Pix {
			img.Pix[i] = 255
		}
		if dots {
			img.Set(20, 20, color.Black)
		}
		at := filepath.Join(t.TempDir(), "p.png")
		f, err := os.Create(at)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		return at
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/broken" {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	for _, x := range []struct {
		url, shot, want string
	}{
		{"/", picture(true), "pass"}, {"/", picture(false), "fail"}, {"/broken", picture(true), "fail"}, {"/", "", ""},
	} {
		var shots []ShotResult
		if x.shot != "" {
			shots = []ShotResult{{PNGPath: x.shot}}
		}
		if v := checkPage(context.Background(), srv.URL+x.url, shots); v.status != x.want {
			t.Errorf("%s: %+v, want %q", x.url, v, x.want)
		}
	}
	if v := checkPage(context.Background(), "http://127.0.0.1:1/", nil); v.status != "fail" {
		t.Errorf("a page that is not there: %+v", v)
	}
}
