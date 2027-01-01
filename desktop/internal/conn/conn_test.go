package conn

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/daemon"
	"github.com/atakang7/axon/v2/daemon/hub"
	"github.com/atakang7/axon/v2/daemon/node"
	"github.com/atakang7/axon/v2/daemon/policy"
	"github.com/atakang7/axon/v2/daemon/roster"
	"github.com/atakang7/axon/v2/daemon/trust"
)

func startTestDaemon(t *testing.T) (*daemon.Daemon, *trust.Keys, string) {
	t.Helper()
	dir := t.TempDir()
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
		VoiceDir: filepath.Join(dir, "voice"),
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
	deskKeys, err := machineKeys.As(node.App, "desktop")
	if err != nil {
		t.Fatalf("machineKeys.As(desktop): %v", err)
	}
	cl := NewWithKeys(deskKeys, nil, filepath.Join(t.TempDir(), "hub"))

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Register a live agent with the machine key and verify Desktop discovers it.
	card := roster.AgentCard{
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
	rules, err := cl.Rules(ctx, addr)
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
	gotEvent := make(chan RelayUpdate, 4)
	go func() {
		_ = cl.StreamEvents(streamCtx, addr, "test-box", func(u RelayUpdate) {
			gotEvent <- u
		})
	}()

	answerCh := make(chan string, 1)
	go func() {
		rawPQ, _ := json.Marshal(policy.Question{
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
	openQs, err := cl.Questions(ctx, addr, "test-box")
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

func TestRequestHubJoinNeverSelfApproves(t *testing.T) {
	hubDir := filepath.Join(t.TempDir(), "hub")
	h, err := hub.Open(hubDir, "hub")
	if err != nil {
		t.Fatalf("hub.Open: %v", err)
	}
	if _, err := h.BootstrapFirst(hub.Manifest{Kind: hub.KindApp, Name: "mobile", Can: []string{"read", "send", "approve", "settings"}}); err != nil {
		t.Fatalf("BootstrapFirst: %v", err)
	}

	cl := NewWithKeys(nil, nil, hubDir)
	st := cl.HubJoinStatus()
	if !st.HasHub || st.Member {
		t.Fatalf("initial HubJoinStatus = %+v, want HasHub=true Member=false", st)
	}

	req, err := cl.RequestHubJoin()
	if err != nil {
		t.Fatalf("RequestHubJoin: %v", err)
	}
	if req.ID == "" || req.Manifest.Key() != "app:desktop" {
		t.Fatalf("unexpected join request: %+v", req)
	}

	// Desktop MUST NOT approve itself.
	if st2 := cl.HubJoinStatus(); st2.Member {
		t.Fatal("Desktop self-approved in Hub; must stay pending until approved by a trusted member")
	}
}
