package fleet

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

// From the phone or another computer, "what is open in shop" is about the
// computer where shop is, whichever one answers.
func TestTheTerminalsOfEveryComputer(t *testing.T) {
	ctx := context.Background()
	side := func(pid, project string) *SessionBridge {
		dir, root := t.TempDir(), filepath.Join(t.TempDir(), project)
		if err := os.Mkdir(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, pid+".json"), []byte(`{"pid":`+pid+`,"cwd":"/x/`+project+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		return NewSessionBridge(dir, func() []control.Project {
			return []control.Project{{Name: project, Path: root, Branch: "main"}}
		})
	}
	here, there := side("11", "blog"), side("22", "shop")
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"name":"pc","local":true,"online":true},{"name":"lab","online":true},{"name":"attic","online":true}]`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := &Coordinator{Local: &control.HTTPClient{BaseURL: srv.URL}, Sessions: here,
		Elsewhere: func(ctx context.Context, machine, tool, args string) (string, string, bool) {
			if machine != "lab" {
				return `{"error":"it is off"}`, "FAILED", true
			}
			out, receipt := (&Coordinator{Sessions: there}).Execute(ctx, tool, args)
			return out, receipt, true
		}}
	do := func(args string) string { out, _ := c.Execute(ctx, "code_sessions", args); return out }

	if out := do(`{"action":"list"}`); !strings.Contains(out, `"id":"tui-11"`) || !strings.Contains(out, `"id":"lab:tui-22"`) || !strings.Contains(out, `"machine":"lab"`) {
		t.Errorf("the list is %s", out)
	}
	for _, target := range []string{"shop", "lab:repo:shop"} {
		if out := do(`{"action":"inspect","target":"` + target + `"}`); !strings.Contains(out, `"project":"shop"`) {
			t.Errorf("looking at %s said %s", target, out)
		}
	}
	if out := do(`{"action":"inspect","target":"nowhere"}`); !strings.Contains(out, "not found") {
		t.Errorf("looking at nothing said %s", out)
	}
	if out := do(`{"action":"message","target":"lab:tui-22","prompt":"make it blue"}`); !strings.Contains(out, "delivered") {
		t.Errorf("the message said %s", out)
	}
	if _, err := os.Stat(filepath.Join(there.VoiceDir, "22.in.json")); err != nil {
		t.Error(err)
	}
	if left, _ := filepath.Glob(filepath.Join(here.VoiceDir, "*.in.json")); len(left) != 0 {
		t.Errorf("this computer got it too: %v", left)
	}
}
