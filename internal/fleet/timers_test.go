package fleet

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/stream"
	"github.com/atakang7/axon/v2/internal/timers"
)

// Work and timers are one list with one stop, and only what was meant stops.
func TestTimersAreUnderWayLikeOtherWork(t *testing.T) {
	c, pc, _ := twoMachines(t)
	kept := timers.New(stream.Open(filepath.Join(t.TempDir(), "stream")))
	pc.SetTimers(kept)
	do := func(args string) string {
		out, _ := c.Execute(context.Background(), "fleet_agents", args)
		return out
	}
	left := func() string {
		l, _ := kept.List(context.Background())
		var names []string
		for _, x := range l {
			names = append(names, x.Label)
		}
		return strings.Join(names, " ")
	}
	start(t, pc, "shop")
	do(`{"action":"remind","seconds":600,"name":"pasta"}`)
	do(`{"action":"remind","seconds":900,"name":"laundry"}`)
	if out := do(`{"action":"list"}`); !strings.Contains(out, "shop") || !strings.Contains(out, "pasta") {
		t.Errorf("list = %s", out)
	}
	if out := do(`{"action":"stop","agent_id":"the pasta timer"}`); left() != "laundry" || working(t, pc) != "shop" {
		t.Errorf("after stopping the pasta (%s): timers %q, working %q", out, left(), working(t, pc))
	}
	if out := do(`{"action":"stop","agent_id":"all"}`); left() != "laundry" || working(t, pc) != "" || !strings.Contains(out, "laundry") {
		t.Errorf("after stopping everything (%s): timers %q, working %q", out, left(), working(t, pc))
	}
	if out := do(`{"action":"stop"}`); left() != "laundry" || !strings.Contains(out, "error") {
		t.Errorf("a stop with no name: %s, timers %q", out, left())
	}
	if out := do(`{"action":"stop","agent_id":"nothing like it"}`); !strings.Contains(out, "error") {
		t.Errorf("stopping something unknown: %s", out)
	}
	if do(`{"action":"stop","agent_id":"timers"}`); left() != "" {
		t.Errorf("timers left: %q", left())
	}
}
