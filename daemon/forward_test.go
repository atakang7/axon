package daemon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/state"
	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/records"
)

// An agent has one road: its own daemon. Far sees the agent's name on the call,
// and nobody from outside can use near as a way through.
func TestTheDaemonCarriesItsAgentsCalls(t *testing.T) {
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")
	far := &Daemon{Name: "far", Folder: t.TempDir()}
	farAddr := serveDaemon(t, far)
	t.Setenv("AXON_ENVS", farAddr)
	t.Setenv("AXON_ENV_LISTEN", "127.0.0.1:1") // not this PC's real daemon
	var signed string
	db := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, signed, _ = r.BasicAuth()
		_, _ = io.WriteString(w, r.URL.Query().Get("query"))
	}))
	defer db.Close()
	near := &Daemon{Name: "near", Folder: t.TempDir(),
		StateStore: &state.ClickHouseStore{DB: records.ClickHouseSink{URL: db.URL, Password: "hidden"}}}
	nearAddr := serveDaemon(t, near)
	nearKeys, farKeys := near.Keys, far.Keys
	approve(t, nearKeys, farKeys)
	approve(t, farKeys, nearKeys)

	agent, err := nearKeys.As(key.Agent, "shop")
	if err != nil {
		t.Fatal(err)
	}
	e := &client.Envs{Via: nearAddr, Keys: agent}
	out, code, err := e.Exec(context.Background(), "far", "echo carried", "", 20)
	if err != nil || code != 0 || !strings.Contains(out, "carried") {
		t.Fatalf("through its daemon: %q %d %v", out, code, err)
	}

	resp, err := agent.Client(0).Get(trust.URL(nearAddr) + "/clickhouse/?query=SELECT+1")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "SELECT 1" || signed != "hidden" {
		t.Errorf("database: %q, signed in with %q", body, signed)
	}

	for _, path := range []string{"/machines", "/clickhouse/?query=x"} {
		resp, err := farKeys.Client(0).Get(trust.URL(nearAddr) + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("another machine got %d from %s", resp.StatusCode, path)
		}
	}
	for who, keys := range map[string]*trust.Keys{"another machine": farKeys, "an agent, to a stranger": agent} {
		req, _ := http.NewRequest(http.MethodPost, trust.URL(nearAddr)+"/exec", strings.NewReader(`{"command":"echo x"}`))
		req.Header.Set(home.MachineHeader, map[bool]string{true: farAddr, false: "127.0.0.1:2"}[keys == farKeys])
		resp, err := keys.Client(0).Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s got %d", who, resp.StatusCode)
		}
	}
}
