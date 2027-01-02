package desktop_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/atakang7/axon/apps/desktop/conn"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/acp"
	"github.com/atakang7/axon/acp/home"
	"github.com/atakang7/axon/daemon"
	"github.com/atakang7/axon/daemon/hub"
	"github.com/atakang7/axon/daemon/trust"
)

func startTestDaemon(t *testing.T) (*daemon.Daemon, *trust.Keys, string) {
	t.Helper()
	dir := t.TempDir()
	// Agents leave their doors in the temp folder, and other tests have agents too.
	for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(k, dir)
	}
	keyDir := filepath.Join(dir, "keys")
	stateDir := filepath.Join(dir, "state")

	machineKeys, err := trust.Open(keyDir, "test-box")
	if err != nil {
		t.Fatalf("trust.Open: %v", err)
	}
	d := &daemon.Daemon{
		Name:     "test-box",
		Keys:     machineKeys,
		StateDir: stateDir,
	}
	srv := httptest.NewUnstartedServer(d.Handler())
	srv.TLS = machineKeys.ServerTLS()
	srv.StartTLS()
	t.Cleanup(srv.Close)

	addr := strings.TrimPrefix(srv.URL, "https://")
	return d, machineKeys, addr
}

func TestConnectionAgentsPermissionsAndRules(t *testing.T) {
	t.Setenv("AXON_ENV_NEIGHBOURS", "off")

	d, machineKeys, addr := startTestDaemon(t)
	t.Setenv("AXON_ENV_LISTEN", addr)

	// Desktop uses its own app key, never the machine key or another window's key.
	h, err := home.At(addr, machineKeys.Self, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	cl := conn.Of(h)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Register a live agent with the machine key and verify Desktop discovers it.
	card := home.Card{
		ID:          "test-box:4242",
		PID:         4242,
		Name:        "coder",
		Machine:     "test-box",
		Project:     "demo",
		Cwd:         t.TempDir(),
		State:       "working",
		Busy:        true,
		CurrentStep: "running tests",
	}
	rawCard, _ := json.Marshal(card)
	regReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, trust.URL(addr)+"/agents/register", bytes.NewReader(rawCard))
	regReq.Header.Set("Content-Type", "application/json")
	regResp, err := machineKeys.Client(5 * time.Second).Do(regReq)
	if err != nil || regResp.StatusCode != http.StatusOK {
		t.Fatalf("register agent: resp=%v err=%v", regResp, err)
	}
	regResp.Body.Close()

	machines := cl.Discover(ctx)
	if len(machines) != 1 {
		t.Fatalf("Discover got %d machines, want 1", len(machines))
	}
	if !machines[0].Trusted || machines[0].Name != "test-box" {
		t.Fatalf("unexpected machine: %+v", machines[0])
	}
	if len(machines[0].Agents) != 1 || machines[0].Agents[0].ID != "test-box:4242" {
		t.Fatalf("unexpected agents: %+v", machines[0].Agents)
	}

	// 2. Rules: GET and POST /v1/rules using Desktop's own key.
	rules, err := h.Rules(ctx, addr)
	if err != nil {
		t.Fatalf("Rules: %v", err)
	}
	if rules.Rules["outside"] != "ask" {
		t.Fatalf("default outside rule = %q, want ask", rules.Rules["outside"])
	}
	updated, err := cl.SetRule(ctx, addr, "outside", "", "never")
	if err != nil {
		t.Fatalf("SetRule: %v", err)
	}
	if updated.Rules["outside"] != "never" {
		t.Fatalf("updated outside rule = %q, want never", updated.Rules["outside"])
	}
	if _, err := cl.SetRule(ctx, addr, "outside", "", "ask"); err != nil {
		t.Fatalf("restore outside rule: %v", err)
	}

	// 3. Permissions: stream /v1/relay/events, receive a live question, and answer it.
	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()
	gotEvent := make(chan conn.RelayUpdate, 4)
	go func() {
		_ = cl.StreamEvents(streamCtx, addr, "test-box", func(u conn.RelayUpdate) {
			gotEvent <- u
		})
	}()

	answerCh := make(chan string, 1)
	go func() {
		rawPQ, _ := json.Marshal(home.Permission{
			Who:        "coder on test-box",
			What:       "run `git status`",
			Where:      "test-box",
			Capability: "outside",
		})
		opt, _, askErr := d.Relay.Ask(ctx, "coder", "", "q-test01", acp.Question{
			ToolCall: acp.Update{ToolCallID: "q-test01", Title: "coder wants to run `git status`", RawInput: rawPQ},
			Options: []acp.Answer{
				{ID: "allow_once", Name: "Once", Kind: "allow_once"},
				{ID: "allow_always", Name: "Always", Kind: "allow_always"},
				{ID: "reject_once", Name: "No", Kind: "reject_once"},
			},
		})
		if askErr != nil {
			answerCh <- "ERR:" + askErr.Error()
			return
		}
		answerCh <- opt
	}()

	// Wait for the question to arrive over SSE.
	select {
	case ev := <-gotEvent:
		if ev.Type != "question" || ev.QuestionID != "q-test01" || ev.Question == nil {
			t.Fatalf("unexpected relay event: %+v", ev)
		}
		if ev.Question.What != "run `git status`" {
			t.Fatalf("question.What = %q", ev.Question.What)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for relay question event")
	}

	// Verify GET /v1/relay/questions also reports it.
	openQs, err := h.Questions(ctx, addr)
	if err != nil || len(openQs) != 1 || openQs[0].QuestionID != "q-test01" {
		t.Fatalf("Questions = (%+v, %v)", openQs, err)
	}

	// Answer with allow_once.
	if err := cl.Answer(ctx, addr, "q-test01", "allow_once"); err != nil {
		t.Fatalf("Answer: %v", err)
	}

	select {
	case picked := <-answerCh:
		if picked != "allow_once" {
			t.Fatalf("daemon received option %q, want allow_once", picked)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for daemon to receive answer")
	}

	// Reject invalid option ids client-side.
	if err := cl.Answer(ctx, addr, "q-test01", "bogus"); err == nil {
		t.Fatal("expected error for invalid option_id")
	}
}

func TestDesktopAsksTheHubAndNeverLetsItselfIn(t *testing.T) {
	d, keys, addr := startTestDaemon(t)
	h, err := home.At(addr, keys.Self, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	cl := conn.Of(h)
	ctx := context.Background()
	if j := cl.Joined(ctx); j.HasHub {
		t.Fatalf("no Hub here yet: %+v", j)
	}
	d.MembersDir = filepath.Join(t.TempDir(), "hub")
	hubHere, err := hub.Open(d.MembersDir, "hub")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hubHere.BootstrapFirst(hub.Manifest{Kind: hub.KindApp, Name: "mobile", Can: []string{"read", "send", "approve", "settings"}}); err != nil {
		t.Fatal(err)
	}
	if j := cl.Joined(ctx); !j.HasHub || j.Member {
		t.Fatalf("before asking: %+v", j)
	}
	if j, err := cl.Join(ctx); err != nil || j.ReqID == "" || j.Member {
		t.Fatalf("asking: %+v %v", j, err)
	}
	if j := cl.Joined(ctx); j.Member {
		t.Fatal("Desktop let itself in")
	}
	members, err := h.Rules(ctx, "")
	if err != nil || members.Name != "test-box" {
		t.Fatalf("rules: %+v %v", members, err)
	}
}
