package browser

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFirstLiveEndpoint(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			w.Write([]byte(`{}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer up.Close()
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()

	if got := firstLiveEndpoint(dead.URL + ", " + up.URL + "/"); got != up.URL {
		t.Fatalf("want %s, got %q", up.URL, got)
	}
	if got := firstLiveEndpoint(dead.URL); got != "" {
		t.Fatalf("want none, got %q", got)
	}
	if got := firstLiveEndpoint(""); got != "" {
		t.Fatalf("want none for empty list, got %q", got)
	}
}
