package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The same promise on the page itself, with the real program: the result's
// page opens through the daemon, and words left on it reach whoever made it.
func TestWordsOnThePageReachItsMaker(t *testing.T) {
	e := newCLIEnv(t)
	shop := filepath.Join(e.work, "shop")
	if err := os.MkdirAll(shop, 0o755); err != nil {
		t.Fatal(err)
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, "<html><body>shop at %s</body></html>", r.URL.RequestURI())
	}))
	t.Cleanup(page.Close)
	people := scriptedPeople(shop)
	e.llm.reply = func(n int, body map[string]any) []string {
		out := people(n, body)
		for i := range out {
			out[i] = strings.Replace(out[i], "page is ready.", "page is ready. See "+page.URL+"/cart", 1)
		}
		return out
	}
	tg := newChat(t)
	e.writeFile(t, filepath.Join(e.userDir, ".env"), "FAKE_KEY=k\nOPENROUTER_API_KEY=k\n")
	e.writeFile(t, filepath.Join(e.userDir, "env-state", "phone.json"), `{"token":"T","chat":7,"after":0}`)
	t.Setenv("AXON_ENVS", "off")
	t.Setenv("AXON_TELEGRAM_URL", tg.URL)
	t.Setenv("AXON_OPENROUTER_URL", e.llm.srv.URL)
	d := startAxonEnv(t, e.work)
	tg.say("I want a shop page", 0)
	tg.reads(t, "The shop page is ready.")

	res, err := http.Get(d.url + "/v1/preview?" + url.Values{"machine": {"here"}, "url": {page.URL + "/cart?a=1"}}.Encode())
	if err != nil {
		t.Fatal(err)
	}
	shown, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(shown), "shop at /cart?a=1") || !strings.Contains(string(shown), "plugin.js") {
		t.Fatalf("the page through the daemon: %d %s", res.StatusCode, shown)
	}
	open := res.Request.URL // where the daemon sent the browser
	post := func(origin string) (int, string) {
		req, _ := http.NewRequest("POST", "http://"+open.Host+"/.axon/feedback", strings.NewReader(`{"text":"make it blue","about":"the title"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	if code, _ := post("https://evil.example"); code != http.StatusForbidden {
		t.Fatalf("another website could speak for the user: %d", code)
	}
	if code, said := post("http://" + open.Host); code != 200 {
		t.Fatalf("the words were refused: %d %s", code, said)
	}
	tg.reads(t, "The shop page is blue now.")
	if b, _ := os.ReadFile(filepath.Join(shop, "shop.txt")); string(b) != "blue" {
		t.Fatalf("shop.txt is %q", b)
	}
	if as := d.agents(t); len(as) != 1 {
		t.Fatalf("somebody else did it: %+v", as)
	}

	for _, out := range []string{"https://example.com/", "file:///etc/passwd", ""} {
		if code, _ := d.call(t, "GET", "/v1/preview?url="+url.QueryEscape(out), ""); code != 400 {
			t.Errorf("%q answered %d", out, code)
		}
	}
}
