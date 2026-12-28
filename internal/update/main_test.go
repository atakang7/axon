package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// The test binary also plays a program that says its version, and an axon
// that updates.
func TestMain(m *testing.M) {
	switch os.Getenv("AXON_TEST_PLAY") {
	case "program":
		exe, _ := os.Executable()
		says, _ := os.ReadFile(exe + ".says")
		fmt.Println(string(says))
		if strings.Contains(string(says), "crash") {
			os.Exit(1)
		}
		os.Exit(0)
	case "updater":
		_, err := Run(context.Background(), Options{
			URL: os.Getenv("AXON_TEST_URL"), Version: "v1.0.0", Exe: os.Getenv("AXON_TEST_EXE"),
			State: os.Getenv("AXON_TEST_EXE") + ".json", Force: os.Getenv("AXON_TEST_FORCE") == "1", Try: starts,
		})
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func starts(context.Context, string) error { return nil }

// house is one computer with an axon, and the place its releases come from.
type house struct {
	Options
	t   *testing.T
	srv *httptest.Server

	mu     sync.Mutex
	tag    string
	bin    []byte
	sums   string
	none   map[string]bool // files the release lacks
	serve  func(w http.ResponseWriter, r *http.Request) bool
	served map[string]int
}

func newHouse(t *testing.T) *house {
	t.Helper()
	h := &house{t: t, none: map[string]bool{}, served: map[string]int{}}
	h.publish("v2.0.0", "the new axon")
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.served[r.URL.Path]++
		tag, bin, sums, none, serve := h.tag, h.bin, h.sums, h.none, h.serve
		h.mu.Unlock()
		if serve != nil && serve(w, r) {
			return
		}
		switch r.URL.Path {
		case "/latest":
			files := []map[string]string{}
			for name, at := range map[string]string{Asset(runtime.GOOS, runtime.GOARCH): "/bin", "checksums.txt": "/sums"} {
				if !none[at] {
					files = append(files, map[string]string{"name": name, "browser_download_url": h.srv.URL + at})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": tag, "assets": files})
		case "/bin":
			_, _ = w.Write(bin)
		case "/sums":
			_, _ = w.Write([]byte(sums))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(h.srv.Close)
	dir := t.TempDir()
	exe := "axon"
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	h.Options = Options{URL: h.srv.URL + "/latest", Version: "v1.0.0", Exe: filepath.Join(dir, exe),
		State: filepath.Join(dir, "config", "state.json"), Try: starts}
	h.put(h.Exe, "the old axon")
	return h
}

func (h *house) publish(tag, bin string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	sum := sha256.Sum256([]byte(bin))
	h.tag, h.bin = tag, []byte(bin)
	h.sums = "00  other\n" + hex.EncodeToString(sum[:]) + "  *" + Asset(runtime.GOOS, runtime.GOARCH) + "\n"
}

func (h *house) answer(f func(w http.ResponseWriter, r *http.Request) bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.serve = f
}

func (h *house) put(path, text string) {
	h.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		h.t.Fatal(err)
	}
}

// says makes the program at exe one that really starts and says this.
func (h *house) says(exe, words string) {
	h.t.Helper()
	h.t.Setenv("AXON_TEST_PLAY", "program")
	self, err := os.Executable()
	if err != nil {
		h.t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		h.t.Fatal(err)
	}
	h.put(exe, string(b))
	h.put(exe+".says", words)
}

func (h *house) run() (Result, error) { return Run(context.Background(), h.Options) }

func (h *house) updates() Result {
	h.t.Helper()
	r, err := h.run()
	if err != nil || !r.Swapped {
		h.t.Fatalf("not updated: %+v, %v", r, err)
	}
	return r
}

func (h *house) fails(why string) {
	h.t.Helper()
	if r, err := h.run(); err == nil || !strings.Contains(err.Error(), why) || r.Swapped {
		h.t.Fatalf("got %+v, %v; want an error with %q", r, err, why)
	}
}

func (h *house) stands(text string) {
	h.t.Helper()
	b, err := os.ReadFile(h.Exe)
	if err != nil || string(b) != text {
		h.t.Fatalf("there stands %.40q, %v; want %q", b, err, text)
	}
}

// tidy checks that nothing half done lies next to the program.
func (h *house) tidy() {
	h.t.Helper()
	for _, like := range []string{".new*", ".old*"} {
		if left, _ := filepath.Glob(h.Exe + like); len(left) > 0 {
			h.t.Fatalf("left behind: %v", left)
		}
	}
}

func (h *house) gone(path string) {
	h.t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		h.t.Fatalf("%s is there: %v", path, err)
	}
}
