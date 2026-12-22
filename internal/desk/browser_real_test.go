package desk

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/proctree"
)

// realBrowser starts Chromium with Axon's extension and the hub between them,
// all apart from the ones the user may have. Chrome itself no longer loads an
// extension this way, so it takes a Chromium.
func realBrowser(t *testing.T) *BrowserBridge {
	bin := os.Getenv("AXON_TEST_CHROMIUM")
	for _, p := range []string{"/opt/pw-browsers/chromium", "chromium", "chromium-browser"} {
		if found, err := exec.LookPath(p); bin == "" && err == nil {
			bin = found
		}
	}
	node, err := exec.LookPath("node")
	if bin == "" || err != nil {
		t.Skip("needs node and a Chromium (AXON_TEST_CHROMIUM)")
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	l.Close()
	dir := t.TempDir()
	ext := filepath.Join(dir, "ext")
	if err := os.CopyFS(ext, os.DirFS("../../chrome-extension")); err != nil {
		t.Fatal(err)
	}
	worker := filepath.Join(ext, "service-worker.js")
	src, _ := os.ReadFile(worker)
	mine := bytes.Replace(src, []byte("127.0.0.1:19335"), []byte("127.0.0.1:"+port), 1)
	if bytes.Equal(src, mine) {
		t.Fatal("the extension's address is not where this test looks for it")
	}
	if err := os.WriteFile(worker, mine, 0o644); err != nil {
		t.Fatal(err)
	}
	said := filepath.Join(dir, "said.log") // what the two said, for when it fails
	run := func(env []string, name string, args ...string) {
		log, err := os.OpenFile(said, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer log.Close()
		ctx, cancel := context.WithCancel(context.Background())
		cmd := proctree.Command(ctx, name, args...) // with its helpers, which write on for a moment
		cmd.Env = append(os.Environ(), env...)
		cmd.Stdout, cmd.Stderr = log, log
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { cancel(); _ = cmd.Wait(); time.Sleep(200 * time.Millisecond) })
	}
	run([]string{"AXON_CHROME_HUB_PORT=" + port, "HOME=" + dir}, node, "../../extension/mentor-bridge.cjs", "--hub")
	run([]string{"HOME=" + dir}, bin, "--headless=new", "--no-sandbox", "--no-first-run", "--mute-audio", "--no-proxy-server",
		"--user-data-dir="+filepath.Join(dir, "profile"), "--disable-extensions-except="+ext, "--load-extension="+ext, "about:blank")
	b := &BrowserBridge{HubURL: "http://127.0.0.1:" + port, HTTP: &http.Client{Timeout: 25 * time.Second}}
	// An extension that was up before the hub looks again within half a minute.
	for end := time.Now().Add(75 * time.Second); !b.Connected(context.Background()); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(end) {
			hub, _ := http.Get(b.HubURL + "/status")
			log, _ := os.ReadFile(said)
			t.Fatalf("the extension never connected; hub %+v; the browser and the hub said:\n%s", hub, log[max(0, len(log)-4000):])
		}
	}
	return b
}

func tone() []byte {
	const rate, secs = 8000, 20
	var b bytes.Buffer
	put := func(v any) { _ = binary.Write(&b, binary.LittleEndian, v) }
	b.WriteString("RIFF")
	put(uint32(36 + rate*secs*2))
	b.WriteString("WAVEfmt ")
	put(uint32(16))
	put([]uint16{1, 1})
	put([]uint32{rate, rate * 2})
	put([]uint16{2, 16})
	b.WriteString("data")
	put(uint32(rate * secs * 2))
	for i := range rate * secs {
		put(int16(8000 * math.Sin(float64(i)/8)))
	}
	return b.Bytes()
}

// The user says "play", "pause", "a bit quieter" and never which tab.
func TestMusicInARealBrowser(t *testing.T) {
	b := realBrowser(t)
	song := tone()
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/song.wav":
			http.ServeContent(w, r, "song.wav", time.Time{}, bytes.NewReader(song))
		case "/music", "/other":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprintf(w, `<title>%s</title><audio controls loop src="/song.wav"></audio><a href="/">Home</a> <a href="/a">Albums</a> <button>Like</button>`, r.URL.Path[1:])
		default:
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>news</title><p>Nothing to hear here.</p><a href="/">Home</a> <a href="/a">World</a> <button>Search</button>`)
		}
	}))
	defer site.Close()
	ctx := context.Background()
	ts := &Toolset{Browser: b}
	do := func(args string) media {
		t.Helper()
		out, receipt := ts.Execute(ctx, "browser_act", args)
		var m media
		if err := json.Unmarshal([]byte(out), &m); err != nil || strings.Contains(receipt, "failed") {
			t.Fatalf("%s: %s (%s)", args, out, receipt)
		}
		return m
	}
	open := func(path string) {
		t.Helper()
		if out, receipt := ts.Execute(ctx, "browser_act", `{"action":"open_url","url":"`+site.URL+path+`"}`); !strings.HasPrefix(receipt, "opened") {
			t.Fatal(out)
		}
	}
	if m := do(`{"action":"pause"}`); m.Found || !strings.Contains(m.Note, "pc_audio") {
		t.Errorf("with no tab: %+v", m)
	}
	open("/music")
	if m := do(`{"action":"play","volume_percent":45}`); !m.Playing || m.Title != "music" || m.Volume != 45 {
		t.Fatalf("play: %+v", m)
	}
	open("/news") // now the last tab has no player
	if m := do(`{"action":"media_status"}`); !m.Playing || m.Title != "music" {
		t.Errorf("status: %+v", m)
	}
	if m := do(`{"action":"pause"}`); m.Playing || m.Title != "music" {
		t.Errorf("pause: %+v", m)
	}
	if m := do(`{"action":"toggle"}`); !m.Playing || m.Title != "music" {
		t.Errorf("toggle: %+v", m)
	}
	open("/other") // two players: a tab that is named is the one that is used
	tabs, err := b.pages(ctx)
	if err != nil || len(tabs) != 3 {
		t.Fatalf("tabs: %+v %v", tabs, err)
	}
	other := tabs[0].id
	if m := do(fmt.Sprintf(`{"action":"play","tab_id":%d}`, other)); !m.Playing || m.Title != "other" {
		t.Errorf("play the other: %+v", m)
	}
	if m := do(fmt.Sprintf(`{"action":"pause","tab_id":%d}`, other)); m.Playing || m.Title != "other" {
		t.Errorf("pause the other: %+v", m)
	}
	if m := do(`{"action":"media_status"}`); !m.Playing || m.Title != "music" {
		t.Errorf("the music should still play: %+v", m)
	}
	if out, _ := ts.Execute(ctx, "browser_act", fmt.Sprintf(`{"action":"eval_js","tab_id":%d,"js":"() => document.title"}`, other)); !strings.Contains(out, "other") {
		t.Errorf("script ran elsewhere: %s", out)
	}
	if m := do(fmt.Sprintf(`{"action":"fullscreen","tab_id":%d}`, other)); !m.Fullscreen {
		t.Errorf("fullscreen: %+v", m)
	}
}
