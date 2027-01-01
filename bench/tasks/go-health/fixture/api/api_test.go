package api

import (
	"net/http/httptest"
	"testing"
)

func TestRoutes(t *testing.T) {
	cases := []struct {
		name, path string
		status     int
	}{
		{"list", "/api/v1/items", 200},
		{"one", "/api/v1/items/0", 200},
		{"missing", "/api/v1/items/9", 404},
	}
	h := Routes()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", c.path, nil))
			if rec.Code != c.status {
				t.Fatalf("%s: got %d want %d", c.path, rec.Code, c.status)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Fatalf("content type %q", ct)
			}
		})
	}
}
