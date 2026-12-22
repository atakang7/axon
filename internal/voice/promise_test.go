package voice

import (
	"context"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/fleet"
)

// A model that says "on it" and does nothing is made to do it: the user is
// never asked to say it again, and never left waiting for nothing.
func TestOnItMeansItIsBeingDone(t *testing.T) {
	const did = "\x00" // the scripted model starts a worker here
	const fails = "\x01"
	const looks = "\x02"
	for name, c := range map[string]struct {
		says    []string
		heard   string
		workers int
		rounds  int
	}{
		"it does it when told":     {[]string{"On it.", did, "It's building the site."}, "On it. It's building the site.", 1, 3},
		"in Turkish":               {[]string{"Tamam, hemen başlatıyorum.", did, "Başladı."}, "Tamam, hemen başlatıyorum. Başladı.", 1, 3},
		"it never does it":         {[]string{"I've started a worker.", "I'm starting it."}, "I've started a worker. " + notStarted, 0, 2},
		"it says why it can't":     {[]string{"I'll build it.", "There is no worker here."}, "I'll build it. There is no worker here.", 0, 2},
		"it spoke of earlier work": {[]string{"I started it an hour ago.", meantBefore}, "I started it an hour ago.", 0, 2},
		"it did it first":          {[]string{did, "On it."}, "On it.", 1, 2},
		"it only looked":           {[]string{looks, "On it.", did, "It runs."}, "On it. It runs.", 1, 4},
		"it failed":                {[]string{fails, "On it.", "It could not be started."}, "On it. It could not be started.", 0, 3},
		"it asks first":            {[]string{"I'll build it in blue, all right?"}, "I'll build it in blue, all right?", 0, 1},
		"only talk":                {[]string{"Paris, since you ask."}, "Paris, since you ask.", 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			mgr := control.NewManager("pc", func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
				return quietWorker{}, nil
			})
			defer mgr.Stop(context.Background(), "all")
			n := 0
			model := &scriptedStreamModel{fn: func(_ []ChatMessage, say func(string)) ChatMessage {
				if n == len(c.says) {
					t.Fatal("asked once too often")
				}
				line := c.says[n]
				n++
				args := map[string]string{did: `{"action":"spawn","prompt":"build a site"}`, fails: `{"action":"steer","agent_id":"w9","prompt":"x"}`, looks: `{"action":"list"}`}[line]
				if args != "" {
					call := ToolCall{ID: "1", Type: "function"}
					call.Function.Name, call.Function.Arguments = "fleet_agents", args
					return ChatMessage{Role: "assistant", ToolCalls: []ToolCall{call}}
				}
				for _, part := range strings.SplitAfter(line, " ") {
					say(part)
				}
				return ChatMessage{Role: "assistant", Content: line}
			}}
			heard := ""
			b := &Brain{Model: model, Fleet: &fleet.Coordinator{Local: mgr}}
			res, err := b.HandleStream(t.Context(), "build me a site", func(d string) { heard += d }, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(strings.Fields(heard), " "); got != c.heard || strings.Join(strings.Fields(res.Spoken), " ") != c.heard {
				t.Errorf("heard %q, spoken %q, want %q", got, res.Spoken, c.heard)
			}
			all, _ := mgr.List(t.Context())
			if len(all) != c.workers || n != c.rounds {
				t.Errorf("%d workers after %d rounds", len(all), n)
			}
		})
	}
}

type quietWorker struct{}

func (quietWorker) PID() int { return 0 }
func (quietWorker) Step(ctx context.Context, _ string, _ func(string)) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}
func (quietWorker) Configure(control.ConfigPatch) error { return nil }
func (quietWorker) Close() error                        { return nil }
