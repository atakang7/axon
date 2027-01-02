package e2e

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/acp/piece"
	"github.com/atakang7/axon/agents/coder/host/hosttest"
)

// realRelease is the real programs of one release, built as ship.sh does.
type realRelease struct {
	dir   string
	files map[string][]byte // as they are downloaded
}

// The programs this test needs; the launcher is "".
var realPieces = []string{piece.Launcher, piece.Coder, piece.Daemon, piece.Terminal}

// whose is the piece each of them is a part of.
var whose = map[string]string{piece.Launcher: "launcher", piece.Coder: "agents/coder", piece.Daemon: "daemon", piece.Terminal: "apps/terminal"}

func buildReleases(t *testing.T, tags ...string) map[string]*realRelease {
	t.Helper()
	if testing.Short() {
		t.Skip("builds axon twice")
	}
	out := map[string]*realRelease{}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for _, tag := range tags {
		out[tag] = &realRelease{dir: t.TempDir(), files: map[string][]byte{}}
		for _, name := range realPieces {
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				to := piece.Path(filepath.Join(out[tag].dir, "axon"), name)
				pkg := "github.com/atakang7/axon/" + whose[name] + "/cmd/" + strings.TrimSuffix("axon-"+name, "-")
				b, err := exec.Command("go", "build", "-ldflags", "-s -w -X github.com/atakang7/axon/acp/piece.Version="+tag, "-o", to, pkg).CombinedOutput()
				if err != nil {
					t.Errorf("build %s: %v\n%s", to, err, b)
				}
			})
		}
	}
	wg.Wait()
	if t.Failed() {
		t.FailNow()
	}
	for _, r := range out {
		var sums strings.Builder
		for _, name := range realPieces {
			b, err := os.ReadFile(piece.Path(filepath.Join(r.dir, "axon"), name))
			if err != nil {
				t.Fatal(err)
			}
			asset := "axon_" + runtime.GOOS + "_" + runtime.GOARCH
			if runtime.GOOS == "windows" {
				asset += ".exe"
			}
			if name != "" {
				asset = "axon-" + name + "_" + runtime.GOOS + "_" + runtime.GOARCH + ".gz"
				var packed bytes.Buffer
				z, _ := gzip.NewWriterLevel(&packed, gzip.BestSpeed)
				_, _ = z.Write(b)
				_ = z.Close()
				b = packed.Bytes()
			}
			r.files[asset] = b
			sum := sha256.Sum256(b)
			fmt.Fprintf(&sums, "%s  %s\n", hex.EncodeToString(sum[:]), asset)
		}
		r.files["checksums.txt"] = []byte(sums.String())
	}
	return out
}

// The whole way an update takes, with the real programs: a new release is out,
// and whoever starts the old axon, or has it running, ends up in the new one.
func TestTheRealProgramUpdatesItselfAndCarriesOn(t *testing.T) {
	releases := buildReleases(t, "v1.0.0", "v2.0.0")
	e := hosttest.New(t)
	e.LLM.Script(func(int, map[string]any) []string {
		return []string{hosttest.TextChunk("hello from the model"), hosttest.UsageChunk(1, 1)}
	})
	// The release page, as GitHub has it.
	mux := http.NewServeMux()
	mux.Handle("/releases/latest", http.RedirectHandler("/releases/tag/v2.0.0", http.StatusFound))
	mux.HandleFunc("/releases/tag/", func(http.ResponseWriter, *http.Request) {})
	mux.HandleFunc("/releases/download/{tag}/{file}", func(w http.ResponseWriter, r *http.Request) {
		if rel := releases[r.PathValue("tag")]; rel != nil && rel.files[r.PathValue("file")] != nil {
			_, _ = w.Write(rel.files[r.PathValue("file")])
			return
		}
		http.NotFound(w, r)
	})
	page := httptest.NewServer(mux)
	t.Cleanup(page.Close)
	t.Setenv("AXON_RELEASE_API", page.URL+"/releases/latest")
	t.Setenv("AXON_NO_AUTO_UPDATE", "")

	// install puts programs of v1.0.0 in a folder of their own.
	install := func(t *testing.T, names ...string) string {
		dir := t.TempDir()
		t.Cleanup(func() {
			// On Windows a child that saves the run keeps its program until it is done.
			for end := time.Now().Add(20 * time.Second); os.RemoveAll(dir) != nil && time.Now().Before(end); {
				time.Sleep(40 * time.Millisecond)
			}
		})
		exe := piece.Path(filepath.Join(dir, "axon"), piece.Launcher)
		for _, name := range append(names, piece.Launcher) {
			b, err := os.ReadFile(piece.Path(filepath.Join(releases["v1.0.0"].dir, "axon"), name))
			if err != nil {
				t.Fatal(err)
			}
			at := piece.Path(exe, name)
			if err := os.WriteFile(at, b, 0o755); err != nil {
				t.Fatal(err)
			}
			if name != piece.Launcher {
				if err := os.WriteFile(at+".tag", []byte("v1.0.0\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		return exe
	}
	versionOf := func(t *testing.T, exe string) string {
		cmd := exec.Command(exe, "-version")
		cmd.Env = append(os.Environ(), "AXON_NO_AUTO_UPDATE=1") // every start updates, this one too
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("-version: %v %s", err, out)
		}
		return string(out)
	}

	// Who has an axon from before there were others has the launcher alone.
	t.Run("an order", func(t *testing.T) {
		exe := install(t)
		if v := versionOf(t, exe); !strings.Contains(v, "1.0.0") {
			t.Fatalf("starts as %q", v)
		}
		cmd := exec.Command(exe, "-prompt", "say hello")
		var errOut strings.Builder
		cmd.Stderr = &errOut
		out, err := cmd.Output()
		if err != nil || strings.Count(string(out), "hello from the model") != 1 {
			t.Fatalf("the order was not answered once: %v\n%s\n%s", err, out, errOut.String())
		}
		// A slow machine may finish the update after the answer: then the next start has it.
		_ = exec.Command(exe, "-prompt", "say hello").Run()
		for _, name := range []string{piece.Launcher, piece.Coder, piece.Terminal} {
			if v := versionOf(t, piece.Path(exe, name)); !strings.Contains(v, "2.0.0") {
				t.Errorf("%q is still %q", name, v)
			}
		}
	})

	// The updater of an axon from before tries the new one under another name,
	// beside the old one.
	t.Run("tried by an old axon", func(t *testing.T) {
		dir := t.TempDir()
		old := piece.Path(filepath.Join(dir, "axon"), piece.Launcher)
		if err := os.WriteFile(old, []byte("an axon that knows no other programs"), 0o755); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(piece.Path(filepath.Join(releases["v2.0.0"].dir, "axon"), piece.Launcher))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(old+".new.7", b, 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(old+".new.7", "-mode", "agile", "-prompt", "Reply with just OK")
		cmd.Env = append(os.Environ(), "AXON_NO_AUTO_UPDATE=1")
		if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "hello from the model") {
			t.Fatalf("%v\n%s", err, out)
		}
	})

	t.Run("a failing order keeps its exit code", func(t *testing.T) {
		err := exec.Command(install(t), "-prompt", "x", "-config", filepath.Join(e.Root, "missing.yaml")).Run()
		if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 1 {
			t.Fatalf("got %v", err)
		}
	})

	t.Run("the daemon", func(t *testing.T) {
		exe, addr := install(t, piece.Daemon), freeAddr(t)
		cmd := exec.Command(exe, "env", "-name", "here", "-folder", e.Work, "-listen", addr)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			endIn(filepath.Dir(exe)) // the new launcher is no child of the old one
			_ = cmd.Wait()
		})
		said := func() string { return readLog(t) }
		for end := time.Now().Add(40 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if strings.Contains(said(), "v2.0.0 on "+addr) && answers(t, "https://"+addr+"/status") {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("the daemon is not in the new release:\n%s", said())
			}
		}
		time.Sleep(1500 * time.Millisecond) // longer than the launcher waits to start another
		if n := strings.Count(said(), "v2.0.0 on "); n != 1 {
			t.Fatalf("started %d times:\n%s", n, said())
		}
	})
}
