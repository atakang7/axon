package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// Two computers: one shows the other's agents, steers them, and opens a page
// that only the other one serves.
func TestTwoDaemonsWorkAsOne(t *testing.T) {
	e := newCLIEnv(t)
	far := startAxonEnvAs(t, "far", e.work)
	t.Setenv("AXON_ENVS", strings.TrimPrefix(far.url, "http://"))
	near := startAxonEnvAs(t, "near", e.work)

	code, out := near.call(t, "POST", "/v1/peer/far/agents/spawn", `{"name":"helper","initial_prompt":"say ok"}`)
	if code != 200 || !strings.Contains(out, "helper") {
		t.Fatalf("spawn on far: %d %s", code, out)
	}
	if list := near.agents(t); len(list) != 0 {
		t.Fatalf("it started here: %+v", list)
	}
	if list := far.agents(t); len(list) != 1 || list[0].Name != "helper" {
		t.Fatalf("far has %+v", list)
	}
	if _, out := near.call(t, "GET", "/v1/mesh/overview", ""); !strings.Contains(out, "helper") || !strings.Contains(out, `"far"`) {
		t.Fatalf("overview: %s", out)
	}

	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "page %s", r.URL.Path) }))
	defer page.Close()
	u, _ := url.Parse(page.URL)
	if code, out := near.call(t, "GET", "/v1/proxy/far/"+u.Port()+"/a/b", ""); code != 200 || out != "page /a/b" {
		t.Fatalf("proxy: %d %s", code, out)
	}
	if code, _ := near.call(t, "GET", "/v1/proxy/nowhere/"+u.Port()+"/", ""); code != 404 {
		t.Fatalf("proxy to nowhere: %d", code)
	}
}
