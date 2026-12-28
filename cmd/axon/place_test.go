package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/daemon"
	"github.com/atakang7/axon/v2/internal/fleet"
)

type idleWorker struct{}

func (idleWorker) PID() int                                                   { return 1 }
func (idleWorker) Step(context.Context, string, func(string)) (string, error) { return "ok", nil }
func (idleWorker) Configure(control.ConfigPatch) error                        { return nil }
func (idleWorker) Close() error                                               { return nil }

// The user names a project, never a machine or a folder.
func TestAProjectIsFoundWhereverItIs(t *testing.T) {
	ctx := context.Background()
	machine := func(name string, projects ...string) (*control.Manager, *httptest.Server, string) {
		folder := t.TempDir()
		for _, p := range projects {
			if err := os.MkdirAll(filepath.Join(folder, "projects", p), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		m := control.NewManager(name, func(context.Context, control.SpawnSpec, string) (control.WorkerHandle, error) {
			return idleWorker{}, nil
		})
		srv := httptest.NewServer((&daemon.Daemon{Name: name, Folder: folder, Control: m}).Handler())
		t.Cleanup(func() { _ = m.Stop(ctx, "all"); srv.Close() })
		return m, srv, folder
	}
	pc, pcAt, pcDir := machine("pc", "Blog", "both")
	lab, labAt, labDir := machine("lab", "my-shop", "both")
	pc.SetPeerDiscovery(func(context.Context) []control.PeerNode {
		return []control.PeerNode{{Name: "pc", Local: true}, {Name: "lab", BaseURL: labAt.URL}, {Name: "attic", BaseURL: "http://127.0.0.1:1"}}
	})
	local := &control.HTTPClient{BaseURL: pcAt.URL}
	c := &fleet.Coordinator{Local: local, Resolve: func(m string) (control.ControlPlane, string) { return machineNamed(local, m) }}
	spawn := func(args string) string {
		out, _ := c.Execute(ctx, "fleet_agents", `{"action":"spawn","prompt":"go",`+args+`}`)
		return out
	}
	where := func(m *control.Manager) string {
		list, _ := m.List(ctx)
		var dirs []string
		for _, a := range list {
			dirs = append(dirs, a.Cwd)
		}
		_ = m.Stop(ctx, "all")
		return strings.Join(dirs, " ")
	}
	for _, x := range []struct {
		args, onPC, onLab, says string
	}{
		{`"project":"blog"`, filepath.Join(pcDir, "projects", "Blog"), "", ""},
		{`"project":"my shop"`, "", filepath.Join(labDir, "projects", "my-shop"), ""},
		{`"project":"both"`, filepath.Join(pcDir, "projects", "both"), "", ""},
		{`"project":"both","machine":"lab"`, "", filepath.Join(labDir, "projects", "both"), ""},
		{`"project":"chop"`, "", "", "my-shop on lab"},
		{`"project":"chop"`, "", "", "does not answer now: attic"},
		{`"project":"../../etc","new_project":true`, "", "", ""},
		{`"project":"Dad Music","new_project":true`, filepath.Join(pcDir, "projects", "dad-music"), "", ""},
		{`"project":"game","new_project":true,"machine":"lab"`, "", filepath.Join(labDir, "projects", "game"), ""},
		// Adding to work whose worker is long gone is new work there.
		{`"action":"steer","agent_id":"my shop"`, "", filepath.Join(labDir, "projects", "my-shop"), ""},
		{`"action":"queue","agent_id":"chop"`, "", "", "no agent is there"},
	} {
		out := spawn(x.args)
		gotPC, gotLab := strings.TrimSpace(where(pc)), strings.TrimSpace(where(lab))
		if gotPC != x.onPC || gotLab != x.onLab || !strings.Contains(out, x.says) {
			t.Errorf("%s: on the PC %q, on the lab %q, said %s", x.args, gotPC, gotLab, out)
		}
		if dir := gotPC + gotLab; dir != "" {
			if _, err := os.Stat(dir); err != nil {
				t.Errorf("%s: %v", x.args, err)
			}
		}
	}
	for _, bad := range []string{"", "..", "a/b", `a\b`, ".git", "_x", " x"} {
		res, err := http.Post(pcAt.URL+"/v1/projects", "application/json", strings.NewReader(`{"name":"`+strings.ReplaceAll(bad, `\`, `\\`)+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusBadRequest {
			t.Errorf("a project called %q: %d", bad, res.StatusCode)
		}
	}
}
