package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
)

// A busy machine picks up at once and answers late. An agent that starts must
// wait for it: missing it costs the agent its devices for the whole session.
func TestABusyMachineIsStillFoundAtTheStart(t *testing.T) {
	keys := keysOf(t, "box")
	addr := serveTLS(t, keys, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(700 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(client.Status{Name: "box"})
	}))
	t.Setenv("AXON_ENV_LISTEN", addr)
	if client.Find(context.Background(), keys, t.TempDir()) == nil {
		t.Fatal("the busy machine was missed")
	}
}
