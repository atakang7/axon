package site

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/feedback"
)

func get(t *testing.T, u string) (int, string, http.Header) {
	t.Helper()
	res, err := http.Get(u)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b), res.Header
}

func TestWordsSaidOnThePageReachItsMaker(t *testing.T) {
	page := `<html><body><h1>Shop</h1></body></html>`
	preview := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Host, "localhost:") {
			http.Error(w, "blocked host "+r.Host, http.StatusForbidden) // as Vite does
			return
		}
		if r.URL.Path == "/data.json" {
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"a":"</body>"}`)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, page)
	}))
	defer preview.Close()
	u, _ := url.Parse(preview.URL)

	var said []feedback.Words
	down := false
	s := &Sites{
		Say: func(_ context.Context, w feedback.Words) (feedback.Receipt, error) {
			said = append(said, w)
			return feedback.Receipt{Line: "On it."}, nil
		},
		Find: func(_ context.Context, machine string, port int) (Upstream, error) {
			if down || machine != "lab" || strconv.Itoa(port) != u.Port() {
				return Upstream{}, errors.New("no such preview")
			}
			return Upstream{URL: u}, nil
		},
		Allow: func(r *http.Request) bool { return r.Header.Get("X-Stranger") == "" },
	}
	defer s.Close()

	live := "http://localhost:" + u.Port() + "/cart?x=1"
	open := s.Open("lab", live)
	if s.Open("LAB", live) != open {
		t.Fatal("one preview got two addresses")
	}
	if got := s.Open("lab", "https://example.com/"); got != "https://example.com/" {
		t.Fatalf("a public page was wrapped: %s", got)
	}
	o, _ := url.Parse(open)
	if o.Path != "/cart" || o.RawQuery != "x=1" || o.Port() == u.Port() {
		t.Fatalf("opened %s", open)
	}
	if code, body, _ := get(t, open); code != 200 || body != strings.Replace(page, "</body>", tag+"</body>", 1) {
		t.Fatalf("page: %d %q", code, body)
	}
	base := "http://" + o.Host
	if _, body, _ := get(t, base+"/data.json"); body != `{"a":"</body>"}` {
		t.Fatalf("data was changed: %q", body)
	}
	if _, body, _ := get(t, base+"/.axon/plugin.js"); body != string(script) {
		t.Fatal("the script is not served")
	}

	if got := At(open, "100.64.0.9"); got != "http://100.64.0.9:"+o.Port()+"/cart?x=1" {
		t.Fatalf("from the phone: %s", got)
	}
	jump := func(live string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/v1/preview?machine=lab&url="+url.QueryEscape(live), nil)
		r.Host = "100.64.0.9:19336"
		s.ServeHTTP(w, r)
		return w
	}
	if w := jump(live); w.Code != 302 || w.Header().Get("Location") != At(open, "100.64.0.9") {
		t.Fatalf("jump: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := jump("https://evil.example/"); w.Code != 400 {
		t.Fatalf("the jump leads anywhere: %d", w.Code)
	}

	post := func(kind string) int {
		res, err := http.Post(base+"/.axon/feedback", kind, strings.NewReader(`{"text":"make it green","about":"<h1>"}`))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		return res.StatusCode
	}
	if post("text/plain") == 200 || len(said) != 0 {
		t.Fatal("another website could speak for the user")
	}
	if post("application/json") != 200 || len(said) != 1 {
		t.Fatal("the words did not arrive")
	}
	if want := (feedback.Words{Text: "make it green", About: "<h1>", Machine: "lab", URL: live}); said[0] != want {
		t.Fatalf("said %+v, want %+v", said[0], want)
	}

	req, _ := http.NewRequest("GET", base+"/", nil)
	req.Header.Set("X-Stranger", "1")
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != http.StatusForbidden {
		t.Fatal("a stranger saw the preview")
	}
	down = true
	if code, body, _ := get(t, base+"/"); code != 502 || !strings.Contains(body, "isn't running") {
		t.Fatalf("a stopped preview: %d %q", code, body)
	}
}

// A result tapped on a phone opens there, whether it came by plain or secure
// address, and the link leads nowhere but to previews.
func TestALinkOpensOnThePhone(t *testing.T) {
	made := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "the page") }))
	defer made.Close()
	at, _ := url.Parse(made.URL)
	s := &Sites{Find: func(context.Context, string, int) (Upstream, error) { return Upstream{URL: at}, nil }}
	defer s.Close()
	for _, host := range []string{"pc.example.ts.net", "100.64.0.7:19336"} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/v1/preview?machine=pc&url="+url.QueryEscape("http://localhost:"+at.Port()+"/a?b=c"), nil)
		r.Host = host
		s.ServeHTTP(w, r)
		to, err := url.Parse(w.Header().Get("Location"))
		if err != nil || to.Hostname() != hostOf(host) || to.RequestURI() != "/a?b=c" {
			t.Fatalf("from %s: %d %q", host, w.Code, w.Header().Get("Location"))
		}
		res, err := http.Get("http://127.0.0.1:" + to.Port() + "/a")
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if !strings.Contains(string(b), "the page") {
			t.Errorf("got %q", b)
		}
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "/v1/preview?machine=pc&url=https://example.com/", nil))
	if w.Code != http.StatusBadRequest {
		t.Errorf("it led away: %d", w.Code)
	}
}
