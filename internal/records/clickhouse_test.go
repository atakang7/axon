package records

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestClickHouseSinkStoresSessionsAndImages(t *testing.T) {
	rows := map[string]map[string]string{}
	var images []map[string]string
	files := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, _ := r.BasicAuth(); u != "collector" || p != "" {
			http.Error(w, "auth", 403)
			return
		}
		q := r.URL.Query().Get("query")
		switch {
		case strings.HasPrefix(q, "INSERT INTO ailog.images"):
			body, _ := io.ReadAll(r.Body)
			for len(body) > 0 {
				var f []string
				for i := 0; i < 6; i++ {
					v, rest, ok := readRowBinaryString(body)
					if !ok {
						t.Fatal("bad RowBinary")
					}
					f, body = append(f, v), rest
				}
				images = append(images, map[string]string{"sha": f[0], "source": f[1], "session": f[2], "path": f[3], "mime": f[4], "body": f[5]})
			}
		case strings.HasPrefix(q, "INSERT INTO ailog.files"):
			sc := bufio.NewScanner(r.Body)
			for sc.Scan() {
				var m map[string]string
				json.Unmarshal(sc.Bytes(), &m)
				files[m["path"]] = m["body"]
			}
		case strings.HasPrefix(q, "SELECT DISTINCT path"):
			for p := range files {
				if strings.HasPrefix(p, r.URL.Query().Get("param_p")) {
					io.WriteString(w, p+"\n")
				}
			}
		case strings.HasPrefix(q, "INSERT INTO ailog.raw"):
			sc := bufio.NewScanner(r.Body)
			sc.Buffer(nil, 64<<20)
			for sc.Scan() {
				var m map[string]string
				if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
					t.Fatal(err)
				}
				if m["sha"] != "" {
					images = append(images, m)
				} else {
					rows[m["source"]+"|"+m["id"]] = m
				}
			}
		case strings.HasPrefix(q, "SELECT body"):
			io.WriteString(w, rows[r.URL.Query().Get("param_s")+"|"+r.URL.Query().Get("param_i")]["body"])
		case strings.HasPrefix(q, "SELECT DISTINCT id"):
			for k := range rows {
				if s, id, _ := strings.Cut(k, "|"); s == r.URL.Query().Get("param_s") {
					io.WriteString(w, id+"\n")
				}
			}
		}
	}))
	defer srv.Close()

	pic := filepath.Join(t.TempDir(), "shot.png")
	f, _ := os.Create(pic)
	png.Encode(f, image.NewRGBA(image.Rect(0, 0, 2000, 1000)))
	f.Close()
	sess, _ := json.Marshal(map[string]any{"started_at": "2026-12-17T10:00:00Z", "messages": []map[string]any{{"role": "user", "images": []string{pic}}}})

	s := ClickHouseSink{URL: srv.URL + "/"}
	ctx := context.Background()
	if err := PutAll(ctx, s, map[string][]byte{"sessions/axon/host/abc.json": sess, "records/axon/host/r1.json": []byte(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if r := rows["axon|host/abc"]; r["started"] != "2026-12-17 10:00:00.000" || r["body"] != string(sess) {
		t.Fatalf("session row = %v", r)
	}
	if files["records/axon/host/r1.json"] == "" || len(rows) != 1 {
		t.Fatalf("a record must go to ailog.files, not raw: rows=%v files=%v", rows, files)
	}
	if len(images) != 1 || images[0]["mime"] != "image/jpeg" || images[0]["path"] != pic {
		t.Fatalf("images = %d", len(images))
	}
	got, err := s.Get(ctx, "sessions/axon/host/abc.json")
	if err != nil || string(got) != string(sess) {
		t.Fatalf("get = %q %v", got, err)
	}
	names, _ := s.List(ctx, "records/axon/")
	if len(names) != 1 || names[0] != "records/axon/host/r1.json" {
		t.Fatalf("list = %v", names)
	}
	// A resend does not upload the picture again.
	PutAll(ctx, s, map[string][]byte{"sessions/axon/host/abc.json": sess})
	if len(images) != 1 {
		t.Fatalf("picture re-sent")
	}
}

// clickHouse answers queries with reply and counts the pictures it kept.
func clickHouse(t *testing.T, reply func(q string, w http.ResponseWriter)) ClickHouseSink {
	t.Helper()
	return clickHouseAt(t, func(q, _ string, w http.ResponseWriter) { reply(q, w) })
}

// clickHouseAt also hands reply the whole query string, parameters included.
func clickHouseAt(t *testing.T, reply func(q, asked string, w http.ResponseWriter)) ClickHouseSink {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		reply(r.URL.Query().Get("query"), r.URL.RawQuery, w)
	}))
	t.Cleanup(srv.Close)
	return ClickHouseSink{URL: srv.URL + "/"}
}

func TestAPictureIsSentAgainAfterAFailedUploadOrANewShot(t *testing.T) {
	var tries, down = 0, true
	s := clickHouse(t, func(q string, w http.ResponseWriter) {
		if !strings.HasPrefix(q, "INSERT INTO ailog.images") {
			return
		}
		tries++
		if down {
			http.Error(w, "busy", 500)
		}
	})
	pic := filepath.Join(t.TempDir(), "again.png")
	if err := os.WriteFile(pic, []byte("one"), 0o600); err != nil {
		t.Fatal(err)
	}
	put := func(want int, why string) {
		t.Helper()
		_ = s.putImages(context.Background(), []chImage{{"axon", "a", pic}})
		if tries != want {
			t.Fatalf("%s: %d uploads, want %d", why, tries, want)
		}
	}
	put(1, "first")
	down = false
	put(2, "after a failed upload")
	put(2, "already stored")
	if err := os.WriteFile(pic, []byte("a new shot"), 0o600); err != nil {
		t.Fatal(err)
	}
	put(3, "a new shot at the same path")
}

func TestAPulledSessionIsPrivate(t *testing.T) {
	s := clickHouse(t, func(q string, w http.ResponseWriter) {
		if strings.HasPrefix(q, "SELECT splitByChar") {
			_, _ = io.WriteString(w, "abc\t1766000000000\t0\tabc\n")
		} else {
			_, _ = io.WriteString(w, `{"messages":[]}`)
		}
	})
	dir := t.TempDir()
	if n, err := PullSessions(context.Background(), s, dir, ""); n != 1 || err != nil {
		t.Fatalf("pulled %d, %v", n, err)
	}
	fi, err := os.Stat(filepath.Join(dir, "abc.json"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
}

func TestPullSessionsUsesWatermarkAndCooldown(t *testing.T) {
	var queries []string
	s := clickHouse(t, func(q string, w http.ResponseWriter) {
		queries = append(queries, q)
		if strings.HasPrefix(q, "SELECT splitByChar") {
			if !strings.Contains(q, "collected_at >") {
				_, _ = io.WriteString(w, "abc\t1766000000000\t0\tabc\n")
			}
		} else {
			_, _ = io.WriteString(w, `{"messages":[]}`)
		}
	})
	dir := t.TempDir()
	// First pull downloads abc and writes watermark.
	if n, err := PullSessions(context.Background(), s, dir, ""); n != 1 || err != nil {
		t.Fatalf("first pull = %d, %v", n, err)
	}
	if len(queries) != 2 {
		t.Fatalf("first pull queries = %d, want 2", len(queries))
	}
	// Immediate second pull within cooldown makes 0 ClickHouse queries.
	if n, err := PullSessions(context.Background(), s, dir, ""); n != 0 || err != nil {
		t.Fatalf("cooldown pull = %d, %v", n, err)
	}
	if len(queries) != 2 {
		t.Fatalf("cooldown pull should not query ClickHouse, got %d", len(queries))
	}
	// After cooldown expires, query uses incremental collected_at > watermark.
	old := pullCooldown
	pullCooldown = 0
	defer func() { pullCooldown = old }()
	if n, err := PullSessions(context.Background(), s, dir, ""); n != 0 || err != nil {
		t.Fatalf("incremental pull = %d, %v", n, err)
	}
	if len(queries) != 3 || !strings.Contains(queries[2], "collected_at >") {
		t.Fatalf("expected incremental watermark query, got %v", queries)
	}
}

// pullSite is a sink that holds sessions by name and answers "newer than" as
// the real one does.
func pullSite(t *testing.T, at map[string]int64) Sink {
	since := regexp.MustCompile(`param_since=(-?\d+)`)
	return clickHouseAt(t, func(q, asked string, w http.ResponseWriter) {
		if !strings.HasPrefix(q, "SELECT splitByChar") {
			_, _ = io.WriteString(w, `{"messages":[]}`)
			return
		}
		after := int64(0)
		if m := since.FindStringSubmatch(asked); m != nil {
			after, _ = strconv.ParseInt(m[1], 10, 64)
		}
		for name, ms := range at {
			if ms > after {
				_, _ = fmt.Fprintf(w, "%s\t%d\t0\t%s\n", name, ms, name)
			}
		}
	})
}

// A talk open here that went on at the other computer comes once it is
// closed here, however much else came in between.
func TestATalkOpenHereComesOnceItIsClosed(t *testing.T) {
	old := pullCooldown
	pullCooldown = 0
	defer func() { pullCooldown = old }()
	const day = int64(24 * 3600 * 1000)
	at := map[string]int64{"open": 1766000000000, "other": 1766000000000 + day}
	s, dir := pullSite(t, at), t.TempDir()
	open := filepath.Join(dir, "open.json")
	if err := os.WriteFile(open, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	was := time.UnixMilli(at["open"] - day)
	if err := os.Chtimes(open, was, was); err != nil {
		t.Fatal(err)
	}
	if n, err := PullSessions(context.Background(), s, dir, open); n != 1 || err != nil {
		t.Fatalf("while open: %d, %v", n, err)
	}
	if b, _ := os.ReadFile(open); string(b) != "old" {
		t.Fatalf("the open talk was replaced: %s", b)
	}
	if n, err := PullSessions(context.Background(), s, dir, ""); n != 1 || err != nil {
		t.Fatalf("once closed: %d, %v", n, err)
	}
	if b, _ := os.ReadFile(open); string(b) == "old" {
		t.Fatal("the talk that went on elsewhere never came")
	}
	// Nothing is held any more, so nothing comes twice.
	if n, err := PullSessions(context.Background(), s, dir, ""); n != 0 || err != nil {
		t.Fatalf("again: %d, %v", n, err)
	}
}

// The first talk ever comes, though this computer's clock runs ahead of the
// sink's, and so does a big one stored just after a small later one.
func TestATalkComesWhateverTheClockSays(t *testing.T) {
	old := pullCooldown
	pullCooldown = 0
	defer func() { pullCooldown = old }()
	at := map[string]int64{}
	s, dir := pullSite(t, at), t.TempDir()
	if n, err := PullSessions(context.Background(), s, dir, ""); n != 0 || err != nil {
		t.Fatalf("empty: %d, %v", n, err)
	}
	at["first"] = time.Now().Add(-time.Hour).UnixMilli()
	if n, err := PullSessions(context.Background(), s, dir, ""); n != 1 || err != nil {
		t.Fatalf("the first: %d, %v", n, err)
	}
	at["big"] = at["first"] - 5000
	if n, err := PullSessions(context.Background(), s, dir, ""); n != 1 || err != nil {
		t.Fatalf("the big one: %d, %v", n, err)
	}
}
