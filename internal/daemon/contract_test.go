package daemon

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// What a daemon promises the agents that work through it, whatever goes wrong
// on the way.

// box is a daemon with a home of its own and an agent's way to it. between
// sees every request before the daemon does.
func box(t *testing.T, between func(next http.Handler) http.Handler) *Envs {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AXON_ENVS", "off")
	h := (&Daemon{Name: "box"}).Handler()
	if between != nil {
		h = between(h)
	}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return &Envs{Addrs: []string{strings.TrimPrefix(srv.URL, "http://")}, Local: t.TempDir()}
}

// cutLine drops the connection of requests to path halfway through the answer.
func cutLine(path string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != path {
				next.ServeHTTP(w, r)
				return
			}
			all := httptest.NewRecorder()
			next.ServeHTTP(all, r)
			_, _ = w.Write(all.Body.Bytes()[:all.Body.Len()/2])
			w.(http.Flusher).Flush()
			panic(http.ErrAbortHandler)
		})
	}
}

func holds(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || strings.TrimSpace(string(got)) != want {
		if len(got) > 60 {
			got = fmt.Appendf(nil, "%d bytes", len(got))
		}
		t.Errorf("%s holds %q (%v), want %q", filepath.Base(path), got, err, want)
	}
}

func onlyHolds(t *testing.T, folder string, want ...string) {
	t.Helper()
	files, _ := os.ReadDir(folder)
	var names []string
	for _, f := range files {
		names = append(names, f.Name())
	}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Errorf("the folder holds %v, want %v", names, want)
	}
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// either is a command for the shell of this machine.
func either(unix, windows string) string {
	if runtime.GOOS == "windows" {
		return windows
	}
	return unix
}

func TestACutLineNeverHalvesAFetchedFile(t *testing.T) {
	e := box(t, cutLine("/fetch"))
	far, here := filepath.Join(t.TempDir(), "far"), filepath.Join(e.Local, "here")
	put(t, far, strings.Repeat("new", 100_000))
	put(t, here, "good")
	if _, err := e.Fetch(context.Background(), "box", far, "here"); err == nil {
		t.Error("a fetch cut in half was called done")
	}
	holds(t, here, "good")
	onlyHolds(t, e.Local, "here")
}

func TestACutLineNeverHalvesTheProject(t *testing.T) {
	e := box(t, cutLine("/mirror/out"))
	here := filepath.Join(e.Local, "here")
	put(t, here, "good")
	out, _, err := e.Exec(context.Background(), "box", either(
		"head -c 300000 /dev/zero > here", "Set-Content -NoNewline -Path here -Value ('0' * 300000)"), "", 0)
	if err != nil || !strings.Contains(out, "copying results back failed") {
		t.Errorf("a cut copy was not told: %q %v", out, err)
	}
	holds(t, here, "good")
	onlyHolds(t, e.Local, "here")
}

// A command that ran out of time says so: an exit code alone reads as its own
// failure.
func TestACommandOutOfTimeSaysSo(t *testing.T) {
	e := box(t, nil)
	out, code, err := e.Exec(context.Background(), "box", either("echo begun; sleep 60", "echo begun; Start-Sleep 60"), "", 1)
	if err != nil || code == 0 || !strings.Contains(out, "time limit of 1 s") {
		t.Errorf("%q, exit %d, %v", out, code, err)
	}
	if out, _, err := e.Exec(context.Background(), "box", "exit 3", "", 60); err != nil || strings.Contains(out, "time limit") {
		t.Errorf("an ordinary failure: %q, %v", out, err)
	}
}

func TestACutLineNeverHalvesASentFile(t *testing.T) {
	folder := t.TempDir()
	at := filepath.Join(folder, "there")
	put(t, at, "good")
	d := &Daemon{Name: "box"}
	r := httptest.NewRequest(http.MethodPost, "/put", io.MultiReader(strings.NewReader("half"), cut{}))
	r.RemoteAddr, r.Host = "127.0.0.1:1", "localhost"
	r.URL.RawQuery = "path=" + strings.ReplaceAll(at, `\`, "%5C")
	w := httptest.NewRecorder()
	d.Handler().ServeHTTP(w, r)
	if w.Code == http.StatusOK {
		t.Error("half a file was called done")
	}
	holds(t, at, "good")
	onlyHolds(t, folder, "there")
}

type cut struct{}

func (cut) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

// The clock's second is no proof that nothing happened within it.
func TestAChangeWithinTheSameSecondComesBack(t *testing.T) {
	e := box(t, nil)
	here := filepath.Join(e.Local, "here")
	put(t, here, "aaaa")
	// The command runs well within the second the file says it is from.
	soon := time.Now().Add(time.Minute).Truncate(time.Second)
	if err := os.Chtimes(here, soon, soon.Add(100*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	stamp := soon.Add(600 * time.Millisecond)
	out, _, err := e.Exec(context.Background(), "box", either(
		fmt.Sprintf("printf bbbb > here && touch -d @%d.6 here || touch -t %s here", stamp.Unix(), stamp.Format("200601021504.05")),
		fmt.Sprintf("Set-Content -NoNewline -Path here -Value bbbb; (Get-Item here).LastWriteTimeUtc = [DateTimeOffset]::FromUnixTimeMilliseconds(%d).UtcDateTime", stamp.UnixMilli())), "", 30)
	if err != nil {
		t.Fatal(out, err)
	}
	if runtime.GOOS == "darwin" {
		t.Skip("touch here only sets whole seconds")
	}
	holds(t, here, "bbbb")
}

// An agent may start a second command while the first still works.
func TestCommandsAtOnceKeepEachOthersWork(t *testing.T) {
	e := box(t, nil)
	put(t, filepath.Join(e.Local, "both"), "old")
	first := make(chan error, 1)
	go func() {
		out, code, err := e.Exec(context.Background(), "box", either(
			"echo made > first; echo new > both; touch begun; sleep 2; cat first both",
			"Set-Content first made; Set-Content both new; Set-Content begun x; Start-Sleep 2; Get-Content first,both"), "", 60)
		if err == nil && (code != 0 || strings.Join(strings.Fields(out), " ") != "made new") {
			err = fmt.Errorf("the first command lost its files: %d %q", code, out)
		}
		first <- err
	}()
	root, _ := mirrorRoot(workspaceID(e.Local))
	for i := 0; ; i++ {
		if _, err := os.Stat(filepath.Join(root, "begun")); err == nil {
			break
		}
		if i > 2000 {
			t.Fatal("the first command never began")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if out, code, err := e.Exec(context.Background(), "box", "echo made > second", "", 60); err != nil || code != 0 {
		t.Fatal(out, code, err)
	}
	if err := <-first; err != nil {
		t.Error(err)
	}
	for name, want := range map[string]string{"first": "made", "both": "new"} {
		holds(t, filepath.Join(e.Local, name), want)
	}
	// With nobody at work, the copy follows the project again.
	os.Remove(filepath.Join(e.Local, "first"))
	put(t, filepath.Join(e.Local, "both"), "mine")
	if out, _, err := e.Exec(context.Background(), "box", either("ls; cat both", "Get-ChildItem -Name; Get-Content both"), "", 60); err != nil ||
		strings.Contains(out, "first") || !strings.Contains(out, "mine") {
		t.Errorf("the copy no longer follows the project: %q %v", out, err)
	}
}

// What an ended command left must not come back over newer work.
func TestAnInterruptedCommandLeavesNothingBehind(t *testing.T) {
	e := box(t, nil)
	here := filepath.Join(e.Local, "here")
	put(t, here, "old")
	ctx, cancel := context.WithCancel(context.Background())
	root, _ := mirrorRoot(workspaceID(e.Local))
	go func() {
		for i := 0; i < 2000; i++ {
			if _, err := os.Stat(filepath.Join(root, "begun")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	if _, _, err := e.Exec(ctx, "box", either("echo half > here; touch begun; sleep 60",
		"Set-Content here half; Set-Content begun x; Start-Sleep 60"), "", 90); err == nil {
		t.Fatal("an interrupted command was called done")
	}
	put(t, here, "newer")
	time.Sleep(300 * time.Millisecond) // the daemon notices that nobody listens
	if out, _, err := e.Exec(context.Background(), "box", either("cat here", "Get-Content here"), "", 30); err != nil || !strings.Contains(out, "newer") {
		t.Errorf("%q %v", out, err)
	}
	holds(t, here, "newer")
}

func TestManyCommandsAtOnce(t *testing.T) {
	e := box(t, nil)
	n := 40
	if runtime.GOOS == "windows" {
		n = 12 // its shell takes a second to start
	}
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, code, err := e.Exec(context.Background(), "box", fmt.Sprintf(either("echo %d > made-%d", "Set-Content -Value %d made-%d"), i, i), "", 120)
			if err != nil || code != 0 || strings.TrimSpace(out) != "" {
				t.Errorf("command %d: %q %d %v", i, out, code, err)
			}
		}()
	}
	wg.Wait()
	for i := range n {
		holds(t, filepath.Join(e.Local, fmt.Sprintf("made-%d", i)), fmt.Sprint(i))
	}
}

// Whatever arrives as a copied project, nothing is written outside its folder.
func FuzzWhateverArrivesStaysInItsFolder(f *testing.F) {
	pack := func(names ...string) []byte {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for _, n := range names {
			_ = w.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: 2})
			_, _ = w.Write([]byte("hi"))
		}
		_ = w.Close()
		return b.Bytes()
	}
	f.Add(pack("a", "b/c"))
	f.Add(pack("../out", "/etc/x", "a/../../out", `..\out`, "C:x", "."))
	f.Add(pack("a", mirrorDeletions, "a/b"))
	f.Add(pack("a")[:700])
	f.Fuzz(func(t *testing.T, sent []byte) {
		around := t.TempDir()
		put(t, filepath.Join(around, "hi"), "mine")
		root := filepath.Join(around, "project")
		_ = os.Mkdir(root, 0o755)
		_, _ = readTar(bytes.NewReader(sent), root, nil)
		onlyHolds(t, around, "hi", "project")
		holds(t, filepath.Join(around, "hi"), "mine")
	})
}

// A link in the project may lead anywhere; what arrives doesn't follow it.
func TestNothingArrivesThroughALink(t *testing.T) {
	outside, root := t.TempDir(), t.TempDir()
	put(t, filepath.Join(outside, "mine"), "mine")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}
	var sent bytes.Buffer
	w := tar.NewWriter(&sent)
	for _, f := range [][2]string{{mirrorDeletions, "link/mine"}, {"link/mine", "theirs"}, {"link/new", "theirs"}, {"good", "yes"}} {
		_ = w.WriteHeader(&tar.Header{Name: f[0], Mode: 0o644, Size: int64(len(f[1]))})
		_, _ = w.Write([]byte(f[1]))
	}
	_ = w.Close()
	if _, err := readTar(&sent, root, nil); err == nil {
		t.Error("nobody was told that files did not arrive")
	}
	onlyHolds(t, outside, "mine")
	holds(t, filepath.Join(outside, "mine"), "mine")
	holds(t, filepath.Join(root, "good"), "yes")
}

// What the user changes here while a command removes it there stays.
func TestAFileChangedHereIsNotRemovedFromThere(t *testing.T) {
	e := box(t, nil)
	here := filepath.Join(e.Local, "here")
	put(t, here, "old")
	root, _ := mirrorRoot(workspaceID(e.Local))
	go func() {
		for i := 0; i < 2000; i++ {
			if _, err := os.Stat(filepath.Join(root, "begun")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		_ = os.WriteFile(here, []byte("newer"), 0o644)
		_ = os.WriteFile(filepath.Join(root, "go"), nil, 0o644)
	}()
	if out, code, err := e.Exec(context.Background(), "box", either(
		"touch begun; until [ -e go ]; do sleep 0.05; done; rm here go",
		"Set-Content begun x; while (-not (Test-Path go)) { Start-Sleep -Milliseconds 50 }; Remove-Item here,go"), "", 60); err != nil || code != 0 {
		t.Fatal(out, code, err)
	}
	holds(t, here, "newer")
}

// An axon that has not been updated yet doesn't tell what a command made.
func TestAnOlderDaemonStillServes(t *testing.T) {
	e := box(t, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/mirror/done" {
				http.NotFound(w, r)
				return
			}
			if r.URL.Path == "/exec" {
				sent, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(bytes.ReplaceAll(sent, []byte(`"work":`), []byte(`"unknown":`))))
			}
			next.ServeHTTP(w, r)
		})
	})
	put(t, filepath.Join(e.Local, "old"), "old")
	if out, code, err := e.Exec(context.Background(), "box", either("rm old; echo made > new", "Remove-Item old; Set-Content new made"), "", 30); err != nil || code != 0 || strings.Contains(out, "failed") {
		t.Fatal(out, code, err)
	}
	onlyHolds(t, e.Local, "new")
	holds(t, filepath.Join(e.Local, "new"), "made")
}
