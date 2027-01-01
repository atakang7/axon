package daemon

import (
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/policy"
	"github.com/atakang7/axon/v2/daemon/trust"
)

// An agent that waits for your yes on another machine knows that it does, so
// it does not take silence for a hang and give up.
func TestTheCallerKnowsAPersonIsBeingAsked(t *testing.T) {
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	t.Setenv("AXON_ENV_LISTEN", "127.0.0.1:1")
	lab, pc := &Daemon{Name: "lab", Folder: t.TempDir()}, keysOf(t, "pc")
	addr := serveDaemon(t, lab)
	lab.gate.rules.Rules[outside] = string(policy.Ask)
	approve(t, lab.Keys, pc)
	approve(t, pc, lab.Keys)

	asking := make(chan bool, 10)
	done := make(chan string, 1)
	go func() {
		out, _, err := (&client.Envs{Addrs: []string{addr}, Keys: pc}).Exec(client.WhileAsking(t.Context(), func(b bool) { asking <- b }), "lab", "echo hi", "", 20)
		if err != nil {
			out = err.Error()
		}
		done <- out
	}()
	wait := func(want bool) {
		t.Helper()
		select {
		case got := <-asking:
			if got != want {
				t.Fatalf("asking = %v, want %v", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("never told that asking is %v", want)
		}
	}
	wait(true)
	you := lab.Keys.Client(5 * time.Second)
	res, err := you.Get(trust.URL(addr) + "/v1/relay/questions")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	id := regexp.MustCompile(`q-[a-z0-9]+`).FindString(string(b))
	res, err = you.Post(trust.URL(addr)+"/v1/relay/answer", "application/json", strings.NewReader(`{"question_id":"`+id+`","option_id":"allow_once"}`))
	if err != nil || res.StatusCode != http.StatusNoContent {
		t.Fatalf("answering %q: %v %v", id, res, err)
	}
	res.Body.Close()
	wait(false)
	if out := <-done; !strings.Contains(out, "hi") {
		t.Fatalf("after the yes: %q", out)
	}
}
