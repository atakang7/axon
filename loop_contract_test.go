package axon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// What the agent's loop promises, whatever the things it uses do: it never
// takes the program down, what was said and done is kept, and the next
// request goes to the model whole.

// whole says what a model service would refuse in a request: a call without
// its result, a result without its call, or an empty message.
func whole(ms []Msg) string {
	open := map[string]bool{}
	for i, m := range ms {
		if m.Role == "tool" {
			if !open[m.ToolCallID] {
				return fmt.Sprintf("message %d is a result nobody asked for (%q)", i, m.ToolCallID)
			}
			delete(open, m.ToolCallID)
			continue
		}
		if len(open) > 0 {
			return fmt.Sprintf("message %d (%s) comes before the results of %v", i, m.Role, open)
		}
		for _, tc := range m.ToolCalls {
			if tc.ID == "" || open[tc.ID] {
				return fmt.Sprintf("message %d has a call with no id of its own (%q)", i, tc.ID)
			}
			var args map[string]any
			if json.Unmarshal([]byte(tc.Function.Arguments), &args) != nil || args == nil {
				return fmt.Sprintf("message %d has a call whose arguments are no JSON object: %q", i, tc.Function.Arguments)
			}
			open[tc.ID] = true
		}
		if m.Content == "" && len(m.ToolCalls) == 0 && len(m.Images) == 0 {
			return fmt.Sprintf("message %d (%s) is empty", i, m.Role)
		}
	}
	if len(open) > 0 {
		return fmt.Sprintf("the request ends before the results of %v", open)
	}
	return ""
}

// checkedModel answers with next and notes every request that is not whole.
type checkedModel struct {
	mu   sync.Mutex
	n    int
	bad  []string
	seen string
	next func(n int, req Request) (*Msg, error)
}

func (m *checkedModel) Complete(_ context.Context, req Request) (*Msg, error) {
	m.mu.Lock()
	m.n++
	n := m.n
	if w := whole(req.Messages); w != "" {
		m.bad = append(m.bad, fmt.Sprintf("request %d: %s", n, w))
	}
	raw, _ := json.Marshal(req.Messages)
	m.seen = string(raw)
	m.mu.Unlock()
	return m.next(n, req)
}

func callsTo(name string, ids ...string) *Msg {
	msg := &Msg{Role: "assistant"}
	for _, id := range ids {
		msg.ToolCalls = append(msg.ToolCalls, toolCallMsg(id, name, `{}`).ToolCalls...)
	}
	return msg
}

func loopAgent(t *testing.T, m Model, tools ...Tool) *Agent {
	t.Helper()
	cfg := noToolsConfig(t)
	cfg.Model, cfg.Tools = m, tools
	cfg.ExcludeBuiltins = append([]string{toolRead, toolSearch}, cfg.ExcludeBuiltins...)
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.settings.Retry.BackoffCap = Duration(time.Millisecond)
	t.Cleanup(func() { _ = a.Close() })
	return a
}

// step runs one request and turns a panic into an error the test can name.
func tryStep(ctx context.Context, a *Agent, say string) (res StepResult, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("the program went down: %v", p)
		}
	}()
	return a.Step(ctx, say)
}

func goesOn(t *testing.T, a *Agent, m *checkedModel, after string) {
	t.Helper()
	m.mu.Lock()
	m.next = func(int, Request) (*Msg, error) { return finalMsg("fine again"), nil }
	m.mu.Unlock()
	res, err := tryStep(context.Background(), a, "and now?")
	if err != nil || res.Assistant != "fine again" {
		t.Errorf("%s: the next request failed: %q, %v", after, res.Assistant, err)
	}
	for _, b := range m.bad {
		t.Errorf("%s: %s", after, b)
	}
	if !strings.Contains(m.seen, "first wish") {
		t.Errorf("%s: what was said before is gone", after)
	}
	kept, err := os.ReadFile(a.session.Path())
	if err != nil || !strings.Contains(string(kept), "and now?") || !strings.Contains(string(kept), "first wish") {
		t.Errorf("%s: the talk was not kept: %v", after, err)
	}
}

// The model gives out at its first, second, third … request, in every way.
func TestAModelThatFailsAtAnyPointLosesNothing(t *testing.T) {
	ways := map[string]func() (*Msg, error){
		"refuses":         func() (*Msg, error) { return nil, errors.New("no such model") },
		"answers nothing": func() (*Msg, error) { return nil, nil },
		"answers empty":   func() (*Msg, error) { return &Msg{Role: "assistant"}, nil },
		"breaks":          func() (*Msg, error) { panic("model broke") },
	}
	for way, fail := range ways {
		for at := 1; at <= 4; at++ {
			t.Run(fmt.Sprintf("%s at %d", way, at), func(t *testing.T) {
				var ran atomic.Int32
				tool := fnTool("work", func(context.Context, json.RawMessage) (string, error) { ran.Add(1); return "done", nil })
				m := &checkedModel{}
				m.next = func(n int, _ Request) (*Msg, error) {
					if n >= at {
						return fail()
					}
					return callsTo("work", fmt.Sprintf("c%d", n), fmt.Sprintf("d%d", n)), nil
				}
				a := loopAgent(t, m, tool)
				if _, err := tryStep(context.Background(), a, "first wish"); err != nil && strings.Contains(err.Error(), "went down") {
					t.Fatal(err)
				}
				if got := int(ran.Load()); got != 2*(at-1) {
					t.Errorf("%d tools ran, want %d", got, 2*(at-1))
				}
				goesOn(t, a, m, way)
			})
		}
	}
}

// One of three tools asked for together breaks; the others' work counts.
func TestAToolThatBreaksIsOnlyAFailedTool(t *testing.T) {
	ways := map[string]func(context.Context, json.RawMessage) (string, error){
		"fails":  func(context.Context, json.RawMessage) (string, error) { return "", errors.New("could not") },
		"breaks": func(context.Context, json.RawMessage) (string, error) { var m map[string]int; m["x"]++; return "", nil },
		"silent": func(context.Context, json.RawMessage) (string, error) { return "", nil },
	}
	for way, fn := range ways {
		for _, together := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s together=%v", way, together), func(t *testing.T) {
				goodName, badName := "good", "bad"
				if together { // the names that share a moment
					goodName, badName = toolSearch, toolRead
				}
				bad := fnTool(badName, fn)
				good := fnTool(goodName, func(context.Context, json.RawMessage) (string, error) { return "good work", nil })
				m := &checkedModel{}
				m.next = func(n int, _ Request) (*Msg, error) {
					if n > 1 {
						return finalMsg("told"), nil
					}
					msg := callsTo(goodName, "a")
					msg.ToolCalls = append(msg.ToolCalls, callsTo(badName, "b").ToolCalls...)
					msg.ToolCalls = append(msg.ToolCalls, callsTo(goodName, "c").ToolCalls...)
					return msg, nil
				}
				a := loopAgent(t, m, bad, good)
				res, err := tryStep(context.Background(), a, "first wish")
				if err != nil || res.Assistant != "told" {
					t.Fatalf("the request did not go on: %q, %v", res.Assistant, err)
				}
				if strings.Count(m.seen, "good work") != 2 {
					t.Errorf("the work of the other tools is lost: %s", m.seen)
				}
				goesOn(t, a, m, way)
			})
		}
	}
}

// Stop is pressed while the model answers, while a tool works, and between
// tools asked for together; with and without the tool listening.
func TestStopAtAnyMomentLeavesAWholeTalk(t *testing.T) {
	for stopAt := 1; stopAt <= 7; stopAt++ {
		for _, listens := range []bool{true, false} {
			t.Run(fmt.Sprintf("%d listens=%v", stopAt, listens), func(t *testing.T) {
				var a *Agent
				var n atomic.Int32
				point := func() bool {
					if int(n.Add(1)) == stopAt {
						a.Interrupt()
						return true
					}
					return false
				}
				tool := fnTool("work", func(ctx context.Context, _ json.RawMessage) (string, error) {
					if point() && listens {
						return "", ctx.Err()
					}
					return "done", nil
				})
				m := &checkedModel{}
				m.next = func(k int, _ Request) (*Msg, error) {
					if point() && listens {
						return nil, context.Canceled
					}
					if k > 2 {
						return finalMsg("finished"), nil
					}
					return callsTo("work", fmt.Sprintf("a%d", k), fmt.Sprintf("b%d", k)), nil
				}
				a = loopAgent(t, m, tool)
				if _, err := tryStep(context.Background(), a, "first wish"); err != nil && !errors.Is(err, ErrInterrupted) {
					t.Fatal(err)
				}
				goesOn(t, a, m, "stop")
			})
		}
	}
}

// What a small model really sends now and then.
func TestCallsNoServiceWouldAcceptAreMended(t *testing.T) {
	one := func(id, name, args string) ToolCall { return toolCallMsg(id, name, args).ToolCalls[0] }
	odd := map[string][]ToolCall{
		"no id":            {one("", "work", `{}`)},
		"two without id":   {one("", "work", `{}`), one("", "work", `{}`)},
		"the same id":      {one("x", "work", `{}`), one("x", "work", `{}`)},
		"half arguments":   {one("x", "work", `{"path": "a.g`)},
		"no arguments":     {one("x", "work", ``)},
		"unknown tool":     {one("x", "make_coffee", `{}`)},
		"no name":          {one("x", "", `{}`)},
		"text beside JSON": {one("x", "work", `{} and then`)},
		"a list":           {one("x", "work", `[1]`)},
		"null":             {one("x", "work", `null`)},
		"odd name":         {one("x", "work<|now|> do", `{}`)},
	}
	for what, tcs := range odd {
		t.Run(what, func(t *testing.T) {
			tool := fnTool("work", func(context.Context, json.RawMessage) (string, error) { return "done", nil })
			m := &checkedModel{}
			m.next = func(n int, _ Request) (*Msg, error) {
				if n > 2 {
					return finalMsg("told"), nil
				}
				return &Msg{Role: "assistant", ToolCalls: append([]ToolCall(nil), tcs...)}, nil
			}
			a := loopAgent(t, m, tool)
			if _, err := tryStep(context.Background(), a, "first wish"); err != nil {
				t.Fatal(err)
			}
			goesOn(t, a, m, what)
		})
	}
}

// A talk of many requests with everything failing now and then: every request
// is whole and within the limit, and every wish is still in the kept talk.
func TestALongTalkWhereEverythingFailsNowAndThen(t *testing.T) {
	wishes := 150
	if testing.Short() {
		wishes = 30
	}
	seed := time.Now().UnixNano()
	r := rand.New(rand.NewSource(seed))
	var rmu sync.Mutex
	roll := func(n int) int { rmu.Lock(); defer rmu.Unlock(); return r.Intn(n) }
	t.Log("seed", seed)
	var a *Agent
	big := strings.Repeat("some output of a command, a line like many others\n", 80)
	tool := fnTool(toolSearch, func(context.Context, json.RawMessage) (string, error) {
		switch roll(12) {
		case 0:
			return "", errors.New("could not")
		case 1:
			a.Interrupt()
			return "half", nil
		case 2:
			panic("tool broke")
		}
		return big[:roll(len(big))], nil
	})
	m := &checkedModel{}
	most := 0
	m.next = func(n int, req Request) (*Msg, error) {
		size := 0
		for _, x := range req.Messages {
			size += len(x.Content)
			for _, tc := range x.ToolCalls {
				size += len(tc.Function.Arguments)
			}
		}
		most = max(most, size)
		switch roll(14) {
		case 0:
			return nil, errors.New("no such model")
		case 1, 2, 3, 4:
			return finalMsg(fmt.Sprintf("answer %d", n)), nil
		case 5:
			return &Msg{Role: "assistant", ToolCalls: callsTo("nothing_like_it", fmt.Sprintf("u%d", n)).ToolCalls}, nil
		}
		var ids []string
		for i := range 1 + roll(3) {
			ids = append(ids, fmt.Sprintf("c%d_%d", n, i))
		}
		return callsTo(toolSearch, ids...), nil
	}
	a = loopAgent(t, m, tool)
	a.SetContextLimit(20000)
	for i := range wishes {
		if _, err := tryStep(context.Background(), a, fmt.Sprintf("wish number %d.", i)); err != nil && strings.Contains(err.Error(), "went down") {
			t.Fatal(err)
		}
		if len(m.bad) > 0 {
			t.Fatalf("wish %d: %s", i, m.bad[0])
		}
	}
	if most > 20000*5 {
		t.Errorf("a request of %d letters was sent, far over the limit of 20000 tokens", most)
	}
	kept, _ := os.ReadFile(a.session.Path())
	for i := range wishes {
		if w := fmt.Sprintf("wish number %d.", i); !strings.Contains(string(kept), w) {
			t.Fatalf("%q is gone from the kept talk", w)
		}
	}
	t.Logf("%d requests, the largest %d letters", m.n, most)
}
