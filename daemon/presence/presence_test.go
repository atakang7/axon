package presence

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/daemon/roster"
	"github.com/atakang7/axon/v2/daemon/trust"
	axon "github.com/atakang7/axon/v2/runtime"
)

// The daemon hears of an agent when it opens and when a step starts or ends,
// and forgets it when it closes.
func TestAnAgentIsAnnouncedUntilItEnds(t *testing.T) {
	cards, gone := make(chan roster.AgentCard, 8), make(chan string, 1)
	keys, err := trust.Open(t.TempDir(), "pc")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			gone <- r.URL.Path
			return
		}
		var c roster.AgentCard
		_ = json.NewDecoder(r.Body).Decode(&c)
		cards <- c
	}))
	srv.TLS = keys.ServerTLS()
	srv.StartTLS()
	defer srv.Close()
	t.Setenv("AXON_ENV_LISTEN", strings.TrimPrefix(srv.URL, "https://"))
	t.Setenv("AXON_ENV", filepath.Join(t.TempDir(), ".env"))
	next := func() roster.AgentCard {
		t.Helper()
		select {
		case c := <-cards:
			return c
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was published")
			return roster.AgentCard{}
		}
	}

	note := Announce(keys)
	a := axon.Activity{SessionID: "s1", Dir: filepath.Join("work", "shop"), Name: "axon", Model: "m"}
	note(a)
	if c := next(); c.Name != "shop" || c.State != "idle" || c.SessionID != "s1" || c.PID != os.Getpid() {
		t.Errorf("opening card: %+v", c)
	}
	a.Busy, a.LastInput = true, "fix  the\ncart "+strings.Repeat("x", 300)
	note(a)
	if c := next(); c.State != "working" || c.CurrentStep != "thinking" || !strings.HasPrefix(c.LastUserInput, "fix the cart x") || len(c.LastUserInput) != 200+len("…") {
		t.Errorf("working card: %+v", c)
	}
	a.Requests = 3 // waits for the next publish
	note(a)
	a.Busy = false
	note(a)
	if c := next(); c.State != "idle" || c.Requests != 3 {
		t.Errorf("finished card: %+v", c)
	}
	a.Ended = true
	note(a)
	if path := <-gone; !strings.HasPrefix(path, "/agents/") {
		t.Errorf("deregistered at %q", path)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(os.Getenv("AXON_ENV")), "voice", "agents", "*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	note(a) // a report after the end is ignored
}
