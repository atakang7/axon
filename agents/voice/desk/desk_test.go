package desk

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTimersFireAndPagesAreReadable(t *testing.T) {
	// 2. TimerManager fires callback accurately.
	fired := make(chan string, 1)
	tm := NewTimerManager(func(label string, _ time.Duration) {
		fired <- label
	})
	if _, err := tm.Set(35*time.Millisecond, "10m-chill-break"); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-fired:
		if got != "10m-chill-break" {
			t.Fatalf("timer label = %q", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timer did not fire")
	}

	// 4. WebLookup StripHTML + DDG HTML parser.
	clean := StripHTML(`<html><head><title>x</title><style>.a{}</style></head><body><h1>Google TV</h1><script>alert(1)</script><p>Unlock bootloader via fastboot.</p></body></html>`)
	if !strings.Contains(clean, "Google TV") || !strings.Contains(clean, "fastboot") || strings.Contains(clean, "alert(1)") {
		t.Fatalf("StripHTML unexpected: %q", clean)
	}
	hits := parseDDGHTML(`<a class="result__a" href="//duckduckgo.com/l/?uddg=https%3A%2F%2Flineageos.org%2Ftv">LineageOS on Google TV</a><a class="result__snippet">Full open-source Android TV build guide.</a>`, 5)
	if len(hits) != 1 || hits[0].URL != "https://lineageos.org/tv" {
		t.Fatalf("parseDDGHTML unexpected: %+v", hits)
	}
}
