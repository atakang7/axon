package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/daemon"
)

// One machine that is busy must not hide the others from an agent that starts.
func TestABusyMachineDoesNotHideTheOthers(t *testing.T) {
	at := func(name string, busy time.Duration) string {
		h := (&daemon.Daemon{Name: name}).Handler()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(busy):
				h.ServeHTTP(w, r)
			case <-r.Context().Done():
			}
		}))
		t.Cleanup(srv.Close)
		return strings.TrimPrefix(srv.URL, "http://")
	}
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	t.Setenv("AXON_ENV_LISTEN", at("pc", 0))
	lab := at("lab", 0)

	t.Setenv("AXON_ENVS", lab)
	if got := whereHint(); !strings.Contains(got, "You are on pc") || !strings.Contains(got, `Machine "lab"`) || strings.Contains(got, "env_list") {
		t.Fatal(got)
	}
	t.Setenv("AXON_ENVS", lab+","+at("attic", 5*time.Second))
	if got := whereHint(); !strings.Contains(got, "You are on pc") || !strings.Contains(got, `Machine "lab"`) || !strings.Contains(got, "env_list") {
		t.Fatal(got)
	}
}
