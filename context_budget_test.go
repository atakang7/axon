package axon

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func resetMeter(t *testing.T) {
	old := meter
	meter = &tokenMeter{}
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
	if got := meter.bytesPerToken("tiny"); got != defaultBytesPerToken {
		t.Fatalf("tiny request calibrated the meter: ratio=%v", got)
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

// Over the size it aims at, the governor changes the context; under it, it
// leaves it alone. The aim is the checkpoint trigger, not the ceiling.
func TestGovernorOnlyActsPastTheSizeItAimsAt(t *testing.T) {
	resetMeter(t)
	small := 100000

	bite := bigHistory(t, 40)
	limited := &Agent{session: bite.s, settings: Settings{Model: ModelConfig{ContextLimit: &small}}.WithDefaults()}
	before, _ := requestInputTokens(Request{Messages: bite.s.ContextMessages(-1)}, "")
	if before <= limited.clearance() {
		t.Fatalf("fixture too small to prove anything: %d", before)
	}
	if err := limited.ensureContextBudget(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if after, _ := requestInputTokens(Request{Messages: bite.s.ContextMessages(-1)}, ""); after >= before {
		t.Fatalf("the fixture does not trigger the governor: %d -> %d", before, after)
	}

	// A ceiling far above the context: nothing to tidy, so nothing changes and
	// the run stays quiet.
	room := bigHistory(t, 40)
	wide := 5_000_000
	quiet := &Agent{session: room.s, settings: Settings{Model: ModelConfig{ContextLimit: &wide}}.WithDefaults()}
	var events []Event
	quiet.onEvent = func(_ context.Context, e Event) { events = append(events, e) }
	before, _ = requestInputTokens(Request{Messages: room.s.ContextMessages(-1)}, "")
	if before >= quiet.clearance() {
		t.Fatalf("fixture too big for this half of the test: %d", before)
	}
	if err := quiet.ensureContextBudget(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	after, _ := requestInputTokens(Request{Messages: room.s.ContextMessages(-1)}, "")
	if after != before || len(events) != 0 {
		t.Fatalf("the governor acted with room to spare: %d -> %d, events %+v", before, after, events)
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
	unlimited := ptr(0)
	b := bigHistory(t, 2)
	// An explicit trigger_tokens still wins: it is the user being specific.
	a := &Agent{session: b.s, settings: Settings{Model: ModelConfig{ContextLimit: unlimited}, Pruner: PrunerSettings{Mode: PruneModerate, TriggerTokens: 50000}}.WithDefaults()}
	if trigger := a.settings.Pruner.Trigger(a.limit()); trigger != 50000 {
		t.Errorf("explicit trigger under an unlimited limit = %d, want 50000", trigger)
	}
	if got := a.checkpointTrigger(); got != 50000 {
		t.Errorf("checkpoint trigger = %d, want the explicit 50000", got)
	}
}

// Two different jobs, two different numbers: the checkpoint decides when the
// session tidies itself, the ceiling caps a request. Turning the ceiling off
// (0) must not stop the checkpoints — or the clearing they do — and an explicit
// trigger_tokens of its own still says the size exactly.
func TestBudgetOffKeepsTheCheckpointSize(t *testing.T) {
	b := bigHistory(t, 2)
	for _, tc := range []struct {
		name       string
		set        *int
		trigger    int
		clearance  int
		checkpoint int
	}{
		{name: "the budget is off", set: ptr(0), clearance: 32000, checkpoint: 32000},
		{name: "nothing is configured", clearance: DefaultContextLimit, checkpoint: 32000},
		{name: "a tight ceiling wins", set: ptr(100000), clearance: 100000, checkpoint: 3200},
		{name: "a wide ceiling leaves the trigger", set: ptr(5000000), clearance: 5000000, checkpoint: 160000},
		{name: "an explicit trigger under no budget", set: ptr(0), trigger: 50000, clearance: 50000, checkpoint: 50000},
	} {
		a := &Agent{session: b.s, settings: Settings{Model: ModelConfig{ContextLimit: tc.set}, Pruner: PrunerSettings{TriggerTokens: tc.trigger}}.WithDefaults()}
		if got := a.clearance(); got != tc.clearance {
			t.Errorf("%s: clearing at %d, want %d", tc.name, got, tc.clearance)
		}
		if got := a.checkpointTrigger(); got != tc.checkpoint {
			t.Errorf("%s: checkpoint at %d, want %d", tc.name, got, tc.checkpoint)
		}
	}
}

// Clearing is housekeeping, never a refusal: a request too large to shrink —
// one huge message that no rule may drop — is still sent rather than failing
// the turn with an error about a budget.
func TestNothingClearableStillSendsTheRequest(t *testing.T) {
	b := newRunBuilder(t)
	b.user(strings.Repeat("x", 500000))
	small := 100000
	a := &Agent{session: b.s, settings: Settings{Model: ModelConfig{ContextLimit: &small}}.WithDefaults()}
	if err := a.ensureContextBudget(context.Background(), nil); err != nil {
		t.Fatalf("a request nothing can shrink must still go: %v", err)
	}
}
