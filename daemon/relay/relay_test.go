package relay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/daemon/hub"
)

func TestRelayIdempotentDeliveryReplayAndPermissionQuestion(t *testing.T) {
	h, err := hub.Open(t.TempDir(), "hub")
	if err != nil {
		t.Fatal(err)
	}
	first, _ := h.BootstrapFirst(hub.Manifest{Kind: hub.KindMachine, Name: "pc", Can: []string{"approve"}})
	req, _ := h.RequestJoin(hub.Manifest{Kind: hub.KindAgent, Name: "coder", Can: []string{"read", "write"}})
	signedCoder, err := h.Approve(first.Key(), req.ID)
	if err != nil {
		t.Fatal(err)
	}

	var runs atomic.Int32
	var gotTrace string
	var srv *Server
	srv = NewServer(
		func(name string) (hub.Manifest, error) {
			if name == "coder" && hub.Verify(h.PublicKey(), signedCoder) == nil {
				return signedCoder, nil
			}
			return hub.Manifest{}, hub.ErrBadSignature
		},
		func(ctx context.Context, m hub.Manifest, env Envelope) (any, error) {
			runs.Add(1)
			gotTrace = env.Traceparent
			srv.Emit(m.Name, env.Traceparent, acp.MethodUpdate, acp.Said(acp.UpdateAgent, "working..."))
			ans, _, err := srv.Ask(ctx, m.Name, env.Traceparent, "q-1", acp.Question{
				SessionID: "s1",
				Options:   []acp.Answer{{ID: "allow_once", Name: "Allow once", Kind: "allow_once"}},
			})
			if err != nil {
				return nil, err
			}
			srv.Emit(m.Name, env.Traceparent, acp.MethodUpdate, acp.Said(acp.UpdateAgent, "done:"+ans))
			return acp.Done{StopReason: acp.StopEndTurn}, nil
		},
	)

	// Simulate a flaky network that drops the first /v1/relay/send attempt after it's handled.
	var droppedOnce atomic.Bool
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/relay/send" && droppedOnce.CompareAndSwap(false, true) {
			// Drop connection on first attempt so client retries with the SAME MsgID.
			http.Error(w, "transient drop", http.StatusServiceUnavailable)
			return
		}
		srv.Handler().ServeHTTP(w, r)
	}))
	defer httpSrv.Close()

	cli := &Client{BaseURL: httpSrv.URL, RetryDelay: 10 * time.Millisecond}
	app := &home.Home{URL: httpSrv.URL, HTTP: httpSrv.Client()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Collect events (and answer the permission question when it arrives).
	var mu sync.Mutex
	var gotEvents []home.Event
	go func() {
		_ = app.Events(ctx, "", func(ev home.Event) {
			mu.Lock()
			gotEvents = append(gotEvents, ev)
			mu.Unlock()
			if ev.Method == acp.MethodAsk {
				_ = app.Answer(ctx, "", home.Answer{QuestionID: ev.QuestionID, OptionID: "allow_once"})
			}
		})
	}()

	traceID := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	env := Envelope{
		MsgID:       "msg-42",
		Agent:       "coder",
		Traceparent: traceID,
		Method:      acp.MethodPrompt,
		Params:      json.RawMessage(`{"sessionId":"s1","prompt":[{"type":"text","text":"build"}]}`),
	}

	// Send once (hits transient 503 then succeeds), then send SAME MsgID again -> must NOT run twice!
	if _, err := cli.Send(ctx, env); err != nil {
		t.Fatalf("first Send: %v", err)
	}
	if _, err := cli.Send(ctx, env); err != nil {
		t.Fatalf("duplicate Send: %v", err)
	}
	if runs.Load() != 1 {
		t.Fatalf("agent ran %d times for duplicate MsgID, want 1", runs.Load())
	}
	if gotTrace != traceID {
		t.Fatalf("traceparent = %q, want %q", gotTrace, traceID)
	}

	// Wait for all 4 sequenced events (working..., Ask, answered, done:allow_once).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(gotEvents)
		mu.Unlock()
		if n >= 4 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(gotEvents) < 4 {
		t.Fatalf("expected 4 events (update, ask, answered, update), got %d", len(gotEvents))
	}
}
