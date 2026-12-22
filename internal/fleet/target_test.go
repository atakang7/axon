package fleet

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// busyWorker works until it is stopped.
type busyWorker struct{ stubWorker }

func (*busyWorker) Step(ctx context.Context, _ string, _ func(string)) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

// twoMachines is a PC and a lab machine that know each other, as the voice on
// the PC sees them.
func twoMachines(t *testing.T) (*Coordinator, *control.Manager, *control.Manager) {
	busy := func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
		return &busyWorker{}, nil
	}
	pc, lab := control.NewManager("pc", busy), control.NewManager("lab", busy)
	pcAt, labAt := httptest.NewServer(control.Handler(pc)), httptest.NewServer(control.Handler(lab))
	pc.SetPeerDiscovery(func(context.Context) []control.PeerNode {
		return []control.PeerNode{{Name: "pc", Local: true}, {Name: "lab", BaseURL: labAt.URL}, {Name: "attic", BaseURL: "http://127.0.0.1:1"}}
	})
	t.Cleanup(func() {
		_, _ = pc.Stop(context.Background(), "all"), lab.Stop(context.Background(), "all")
		pcAt.Close()
		labAt.Close()
	})
	local := &control.HTTPClient{BaseURL: pcAt.URL}
	return &Coordinator{Local: local, Resolve: func(m string) (control.ControlPlane, string) {
		switch m {
		case "", "pc":
			return local, "pc"
		case "lab":
			return &control.HTTPClient{BaseURL: labAt.URL}, "lab"
		}
		return local, "local"
	}}, pc, lab
}

func working(t *testing.T, m *control.Manager) string {
	t.Helper()
	list, err := m.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, a := range list {
		if a.Status == control.StatusWorking {
			names = append(names, a.Name)
		}
	}
	return strings.Join(names, " ")
}

func start(t *testing.T, m *control.Manager, name string) {
	t.Helper()
	if _, err := m.Spawn(context.Background(), control.SpawnSpec{Name: name, Project: name + "-app", InitialPrompt: "go"}); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(3 * time.Second); !strings.Contains(working(t, m), name); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s never began", name)
		}
	}
}

func TestWhoTheUserMeans(t *testing.T) {
	c, pc, lab := twoMachines(t)
	ctx := context.Background()
	do := func(args string) string { out, _ := c.Execute(ctx, "fleet_agents", args); return out }

	if out := do(`{"action":"stop"}`); !strings.Contains(out, "no agent is there") {
		t.Errorf("stopping nobody said %s", out)
	}
	start(t, pc, "shop")
	start(t, lab, "blog")
	if out := do(`{"action":"list"}`); !strings.Contains(out, "shop") || !strings.Contains(out, "blog") {
		t.Errorf("the list misses a machine: %s", out)
	}
	pc.SetDoes(func(m string) []string { return map[string][]string{"lab": {"answers their phone chat"}}[m] })
	if out := do(`{"action":"machines"}`); !strings.Contains(out, `{"name":"pc","this_one":true,"under_way":["shop`) ||
		!strings.Contains(out, `{"name":"lab","does":["answers their phone chat"],"under_way":["blog`) {
		t.Errorf("the computers are: %s", out)
	}
	// "Stop" with two at work is a question, and stops nobody.
	if out := do(`{"action":"stop"}`); !strings.Contains(out, "ask which") || working(t, pc) != "shop" || working(t, lab) != "blog" {
		t.Errorf("a bare stop said %s, working %q %q", out, working(t, pc), working(t, lab))
	}
	// A machine that is off must not mean this one.
	if out := do(`{"action":"spawn","machine":"attic","name":"x","prompt":"go"}`); !strings.Contains(out, "cannot be reached") || !strings.Contains(out, "lab") || working(t, pc) != "shop" {
		t.Errorf("work for the attic said %s, working %q", out, working(t, pc))
	}
	// "All" is honest about what it did not reach.
	if out := do(`{"action":"stop","agent_id":"all","machine":"pc"}`); !strings.Contains(out, "blog") || strings.Contains(out, "shop") || working(t, pc) != "" {
		t.Errorf("stop all said %s, working %q", out, working(t, pc))
	}
	// Without a machine it means every one, whichever heard it.
	start(t, pc, "shop")
	if out := do(`{"action":"stop","agent_id":"all"}`); !strings.Contains(out, `"stopped_all_on":["lab","pc"]`) || working(t, pc)+working(t, lab) != "" {
		t.Errorf("stop everything said %s, working %q %q", out, working(t, pc), working(t, lab))
	}
	start(t, lab, "blog")
	// By its project, on another machine.
	if out := do(`{"action":"stop","agent_id":"Blog-App"}`); !strings.Contains(out, `"ok":true`) || working(t, lab) != "" {
		t.Errorf("stopping by project said %s, working %q", out, working(t, lab))
	}
	// As it is said, not as it is written.
	start(t, lab, "blog")
	if out := do(`{"action":"queue","agent_id":"blog app","prompt":"and blue"}`); !strings.Contains(out, `"agent_id":"lab:`) {
		t.Errorf("adding by a spoken name said %s", out)
	}
	if out := do(`{"action":"stop","agent_id":"blog app"}`); !strings.Contains(out, `"ok":true`) || working(t, lab) != "" {
		t.Errorf("stopping by a spoken name said %s, working %q", out, working(t, lab))
	}
	// The only one at work is the one meant.
	start(t, lab, "game")
	if out := do(`{"action":"stop"}`); !strings.Contains(out, `"ok":true`) || working(t, lab) != "" {
		t.Errorf("a bare stop of one said %s, working %q", out, working(t, lab))
	}
}

// A message nobody can read is not reported as delivered.
func TestAMessageToNobody(t *testing.T) {
	dir, root := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "4242.json"), []byte(`{"pid":4242,"cwd":"/x/shop"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "shop"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	sb := NewSessionBridge(dir, func() []control.Project { return []control.Project{{Name: "shop", Path: filepath.Join(root, "shop")}} })
	sb.Alive = func(int) bool { return false }
	if l := sb.List(context.Background()); len(l) != 0 {
		t.Errorf("a closed terminal is listed: %+v", l)
	}
	for _, target := range []string{"tui-4242", "shop"} {
		if out, err := sb.Message(context.Background(), target, "hi"); err == nil || !strings.Contains(err.Error(), "nobody got the message") {
			t.Errorf("%s: %s, %v", target, out, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "4242.in.json")); err == nil {
		t.Error("the message was left for a closed terminal")
	}
}
