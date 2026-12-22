package runner

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// Every turn is a new conversation there, so each one says where the work is
// and what was said before.
func TestAntigravityKnowsItsFolderAndWhatWasSaid(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/GetConversation") {
			_, _ = w.Write([]byte(`{"state":{"runState":"RUN_STATE_IDLE","summary":"The cart has a button"}}`))
			return
		}
		var in struct{ Prompt []struct{ Text string } }
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || len(in.Prompt) != 1 {
			t.Error(err, in)
			return
		}
		got = append(got, in.Prompt[0].Text)
		_, _ = w.Write([]byte(`{"conversation":{"id":"c1"}}`))
	}))
	defer srv.Close()
	dir := t.TempDir()
	d := &AntigravityDriver{Address: srv.URL, PollInterval: time.Millisecond}
	h, err := d.Open(t.Context(), control.SpawnSpec{Cwd: dir}, "worker-1")
	if err != nil {
		t.Fatal(err)
	}
	for _, say := range []string{"add a cart button", "make it green too"} {
		if _, err := h.Step(t.Context(), say, nil); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 2 || !strings.Contains(got[0], dir) || strings.Contains(got[0], "said so far") {
		t.Fatalf("%q", got)
	}
	for _, want := range []string{dir, "add a cart button", "The cart has a button"} {
		if !strings.Contains(got[1], want) {
			t.Errorf("the second turn does not know %q: %q", want, got[1])
		}
	}
	if !strings.HasSuffix(got[1], "make it green too") {
		t.Errorf("%q", got[1])
	}
}
