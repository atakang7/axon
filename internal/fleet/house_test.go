package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

type toolWorker struct {
	step func(prompt string) (string, error)
}

func (w toolWorker) PID() int { return 1 }
func (w toolWorker) Step(_ context.Context, p string, _ func(string)) (string, error) {
	return w.step(p)
}
func (toolWorker) Interrupt() bool                     { return true }
func (toolWorker) Configure(control.ConfigPatch) error { return nil }
func (toolWorker) Close() error                        { return nil }

// The whole of it: the user gives one agent a job from the command, it starts
// a helper on another machine with its tool, and answers with its report.
func TestOneOrderBecomesATeam(t *testing.T) {
	var lab, pc *control.Manager
	workers := func(m **control.Manager) control.WorkerFactory {
		return func(_ context.Context, self control.SpawnSpec, _ string) (control.WorkerHandle, error) {
			self.Machine = (*m).Machine()
			_, call := AgentTool(*m, self)
			return toolWorker{func(prompt string) (string, error) {
				switch {
				case strings.HasPrefix(prompt, "finish the shop"):
					raw, _ := json.Marshal(map[string]string{"action": "start", "name": "tester", "job": "run the tests", "machine": "pc"})
					return call(context.Background(), raw)
				case strings.HasPrefix(prompt, "[Report from tester"):
					return "The shop is finished. " + prompt, nil
				}
				time.Sleep(50 * time.Millisecond)
				return "all green", nil
			}}, nil
		}
	}
	lab, pc = control.NewManager("lab", workers(&lab)), control.NewManager("pc", workers(&pc))
	ls, ps := httptest.NewServer(control.Handler(lab)), httptest.NewServer(control.Handler(pc))
	defer ls.Close()
	defer ps.Close()
	lab.SetPeerDiscovery(func(context.Context) []control.PeerNode {
		return []control.PeerNode{{Name: "lab", Local: true}, {Name: "pc", BaseURL: ps.URL}}
	})
	pc.SetPeerDiscovery(func(context.Context) []control.PeerNode {
		return []control.PeerNode{{Name: "lab", BaseURL: ls.URL}, {Name: "pc", Local: true}}
	})
	fleet := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := Command(context.Background(), &control.HTTPClient{BaseURL: ls.URL}, args, &out)
		return out.String(), err
	}

	if out, err := fleet("start", "-name", "boss", "finish", "the", "shop"); err != nil || !strings.Contains(out, "boss works on it") {
		t.Fatal(out, err)
	}
	var out string
	var err error
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end) && !strings.Contains(out, "finished"); time.Sleep(20 * time.Millisecond) {
		if out, err = fleet("show", "boss"); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(out, "all green") {
		t.Fatal(out)
	}
	if out, err = fleet(); err != nil || !strings.Contains(out, "\n  tester") {
		t.Fatalf("list %v\n%s", err, out)
	}
	if out, err = fleet("send", "tester", "again"); err != nil {
		t.Fatal(out, err)
	}
	if _, err = fleet("send", "nobody", "x"); err == nil || !strings.Contains(err.Error(), "there are boss") {
		t.Fatal(err)
	}
	if _, err = fleet("start", "-on", "mars", "x"); err == nil {
		t.Fatal("started on a machine that is not there")
	}
	if out, err = fleet("stop", "boss"); err != nil {
		t.Fatal(out, err)
	}
	if out, err = fleet("list"); err != nil || strings.TrimSpace(out) != "no agents" {
		t.Fatalf("after stop: %v\n%s", err, out)
	}
}
