package axon

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func resetMeter(t *testing.T) {
	old := meter
	meter = &tokenMeter{ratio: map[string]float64{}}
	t.Cleanup(func() { meter = old })
}

func TestTokenMeterCalibratesPerModelFromProviderUsage(t *testing.T) {
	resetMeter(t)
	if got := meter.tokens("m", 30000); got < 10000 {
		t.Fatalf("uncalibrated estimate must be conservative, got %d", got)
	}
	// Provider reports 4 bytes/token for m: estimates for m drop accordingly.
	for range 20 {
		meter.observe("m:free", 40000, 10000)
	}
	if got := meter.tokens("m", 40000); got < 10000 || got > 11500 {
		t.Fatalf("calibrated estimate %d, want ~10000 plus safety margin", got)
	}
	// An unobserved model never gets a laxer ratio than the default.
	if got := meter.tokens("other", 30000); got < 10000 {
		t.Fatalf("unknown model estimate %d is not conservative", got)
	}
	// Tiny payloads are template-dominated noise and do not calibrate.
	meter.observe("tiny", 100, 90)
	if _, ok := meter.ratio["tiny"]; ok {
		t.Fatal("tiny request calibrated the meter")
	}
}

func TestCheckpointRequestsGetTheirOwnLargerBudget(t *testing.T) {
	resetMeter(t)
	limit := ModelLimit{Tokens: 70000}
	big := Request{Messages: []Msg{{Role: "user", Content: strings.Repeat("func x() {}\n", 25000)}}}
	if err := checkRequestBudget(big, "", limit); err == nil {
		t.Fatal("main-agent request over the limit accepted")
	}
	big.InputLimit = PrunerInputLimit
	if err := checkRequestBudget(big, "", limit); err != nil {
		t.Fatal("a checkpoint could not see a context the main agent overflowed:", err)
	}
}

// model.context_limit is the user's number: 0 removes the ceiling, unset is
// the default, and a negative typo falls back rather than inventing a third
// kind of budget.
func TestContextLimitIsConfigurableFromZeroToUnlimited(t *testing.T) {
	for _, tc := range []struct {
		name      string
		set       *int
		want      int
		unlimited bool
	}{
		{name: "unset is the default", want: DefaultContextLimit},
		{name: "zero is unlimited", set: ptr(0), unlimited: true},
		{name: "a small ceiling is obeyed", set: ptr(2000), want: 2000},
		{name: "a large ceiling is obeyed", set: ptr(5_000_000), want: 5_000_000},
		{name: "a negative falls back", set: ptr(-1), want: DefaultContextLimit},
	} {
		got := Settings{Model: ModelConfig{ContextLimit: tc.set}}.WithDefaults().Model.Limit()
		if got.Unlimited != tc.unlimited || got.Resolved() != tc.want {
			t.Fatalf("%s: %+v, want tokens %d unlimited %v", tc.name, got, tc.want, tc.unlimited)
		}
	}
}

// The ceiling reaches the wire: a request over a small configured limit is
// refused here, not by the provider.
func TestConfiguredContextLimitBlocksTheRequest(t *testing.T) {
	resetMeter(t)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer server.Close()

	small, _ := NewClient(ClientConfig{Provider: Provider{BaseURL: server.URL, Model: "m"}, ContextLimit: 1000})
	msg := []Msg{{Role: "user", Content: strings.Repeat("word ", 5000)}}
	if _, err := small.Complete(context.Background(), Request{Messages: msg}); err == nil {
		t.Fatal("a request over the configured limit was sent")
	}

	// The same request with the ceiling off goes through: there is no limit
	// to exceed, which is what context_limit: 0 means.
	open, _ := NewClient(ClientConfig{Provider: Provider{BaseURL: server.URL, Model: "m"}, Unlimited: true})
	if _, err := open.Complete(context.Background(), Request{Messages: msg}); err != nil {
		t.Fatalf("an unlimited client refused a large request: %v", err)
	}
	if calls != 1 {
		t.Fatalf("network calls = %d, want 1 (the unlimited one)", calls)
	}
}

// With the limit off the governor leaves the context alone: nothing is
// cleared or folded, because nothing was asked to stay small. The same
// session under a limit small enough to bite must change, or the assertion
// below proves nothing.
func TestUnlimitedContextSkipsTheGovernor(t *testing.T) {
	resetMeter(t)
	small := 100000

	bite := bigHistory(t, 40)
	limited := &Agent{session: bite.s, settings: Settings{Model: ModelConfig{ContextLimit: &small}}.WithDefaults()}
	before, _ := requestInputTokens(Request{Messages: bite.s.ContextMessages(-1)}, "")
	if before <= small {
		t.Fatalf("fixture too small to prove anything: %d", before)
	}
	if err := limited.ensureContextBudget(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if after, _ := requestInputTokens(Request{Messages: bite.s.ContextMessages(-1)}, ""); after >= before {
		t.Fatalf("the fixture does not trigger the governor: %d -> %d", before, after)
	}

	b := bigHistory(t, 40)
	unlimited := ptr(0)
	a := &Agent{session: b.s, settings: Settings{Model: ModelConfig{ContextLimit: unlimited}}.WithDefaults()}
	var events []Event
	a.onEvent = func(_ context.Context, e Event) { events = append(events, e) }
	before, _ = requestInputTokens(Request{Messages: b.s.ContextMessages(-1)}, "")
	if err := a.ensureContextBudget(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	after, _ := requestInputTokens(Request{Messages: b.s.ContextMessages(-1)}, "")
	if after != before {
		t.Fatalf("an unlimited budget rewrote the context: %d -> %d", before, after)
	}
	if len(events) != 0 {
		t.Fatalf("an unlimited budget reported events: %+v", events)
	}
}

func TestInputBudgetBlocksNetworkIncludingToolSchema(t *testing.T) {
	resetMeter(t)
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++ }))
	defer server.Close()
	c, _ := NewClient(ClientConfig{Provider: Provider{BaseURL: server.URL, Model: "test"}, ContextLimit: 70000})
	for _, req := range []Request{
		{Messages: []Msg{{Role: "user", Content: strings.Repeat("界", 70000)}}},
		{Tools: []ToolSpec{{Name: "big", Schema: map[string]any{"description": strings.Repeat("x", 250000)}}}},
	} {
		if _, err := c.Complete(context.Background(), req); err == nil {
			t.Fatal("oversized request accepted")
		}
	}
	if calls != 0 {
		t.Fatal("oversized request reached network")
	}
}

// Over the limit, stale copies go first, then the oldest results; the newest
// messages stay, and clearing stops at the low-water mark.
func TestClearingTakesStaleCopiesFirstThenTheOldestAndKeepsTheTail(t *testing.T) {
	b := newRunBuilder(t)
	b.user("work")
	big := strings.Repeat("x", 40000)
	b.call(toolRead, map[string]any{"path": "a.go"}, "a v1 "+big, false)
	oldA := b.s.Messages[len(b.s.Messages)-1].ID
	b.call(toolRead, map[string]any{"path": "b.go"}, "b "+big, false)
	oldB := b.s.Messages[len(b.s.Messages)-1].ID
	b.call(toolRead, map[string]any{"path": "a.go"}, "a v2 "+big, false)
	newA := b.s.Messages[len(b.s.Messages)-1].ID
	for i := 0; i < tailKeep; i++ {
		b.call(toolExec, map[string]any{"command": fmt.Sprintf("echo %d", i)}, "ok "+big, false)
	}
	a := &Agent{session: b.s}
	// Clearing one big result brings this total to the low-water mark.
	if n := a.clearOldResults(contextLowWater(HardContextLimit)+contextTokens(30000), contextLowWater(HardContextLimit)); n != 1 {
		t.Fatalf("cleared %d results, want 1", n)
	}
	if !msgByID(b.s, oldA).Parked || msgByID(b.s, oldB).Parked || msgByID(b.s, newA).Parked {
		t.Fatal("the stale copy of a.go must go first, before older fresh results")
	}
	a.clearOldResults(1<<30, contextLowWater(HardContextLimit))
	if !msgByID(b.s, oldB).Parked || !msgByID(b.s, newA).Parked {
		t.Fatal("past the stale copies, the oldest results go")
	}
	for _, m := range b.s.Messages[len(b.s.Messages)-tailKeep:] {
		if m.Parked {
			t.Fatalf("a result in the newest %d messages was cleared", tailKeep)
		}
	}
}

// The checkpoint trigger is a share of the context limit, not a fixed size:
// it is the size the context is actually held to. These are the sizes axon has
// always used at the 1M default, and they must move when the limit moves.
func TestCheckpointTriggerFollowsTheContextLimit(t *testing.T) {
	for _, tc := range []struct {
		mode PruneMode
		want int
	}{
		{PruneExtreme, 20000},
		{PruneModerate, 32000},
		{PruneLow, 48000},
	} {
		p := PrunerSettings{Mode: tc.mode}
		if got := p.Trigger(ResolveContextLimit(1000000)); got != tc.want {
			t.Errorf("%s trigger at 1M = %d, want %d", tc.mode, got, tc.want)
		}
		// A 200K limit must checkpoint at a fifth of that size, not at 32K.
		if got, want := p.Trigger(ResolveContextLimit(200000)), tc.want/5; got != want {
			t.Errorf("%s trigger at 200K = %d, want %d", tc.mode, got, want)
		}
	}
}

// No ceiling means nothing forces a checkpoint: an unlimited context asks for
// the whole thing to be kept, even though the governor returns early.
func TestUnlimitedContextHasNoCheckpointTrigger(t *testing.T) {
	p := PrunerSettings{Mode: PruneModerate}
	if got := p.Trigger(ResolveContextLimit(0)); got != 0 {
		t.Errorf("trigger with an unlimited limit = %d, want 0", got)
	}
	// An explicit trigger_tokens still wins: it is the user being specific.
	p.TriggerTokens = 50000
	if got := p.Trigger(ResolveContextLimit(0)); got != 50000 {
		t.Errorf("explicit trigger under an unlimited limit = %d, want 50000", got)
	}
}
