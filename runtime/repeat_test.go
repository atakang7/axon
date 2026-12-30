package axon

import "testing"

func TestRepeatGuard(t *testing.T) {
	var g repeatGuard
	for i := 0; i < repeatLimit; i++ {
		if msg := g.blocked("wait_for", `{"text":"x"}`); msg != "" {
			t.Fatalf("call %d blocked early", i+1)
		}
		g.record("wait_for", `{"text":"x"}`, "timeout")
	}
	if g.blocked("wait_for", `{"text":"x"}`) == "" {
		t.Fatal("third identical call with the same result was not blocked")
	}
	if g.blocked("wait_for", `{"text":"y"}`) != "" {
		t.Error("different arguments blocked")
	}
	g.reset()
	if g.blocked("wait_for", `{"text":"x"}`) != "" {
		t.Error("still blocked after reset")
	}
}

func TestRepeatGuardNewOutputRestarts(t *testing.T) {
	var g repeatGuard
	g.record("bash", "go test", "FAIL a")
	g.record("bash", "go test", "FAIL b")
	g.record("bash", "go test", "FAIL b")
	if g.blocked("bash", "go test") == "" {
		t.Fatal("two identical results in a row should block")
	}
	var h repeatGuard
	h.record("bash", "go test", "FAIL a")
	h.record("bash", "go test", "ok")
	if h.blocked("bash", "go test") != "" {
		t.Error("changed output must not block")
	}
}
