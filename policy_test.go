package axon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/records"
)

func policySettings(p Policy, route string, only bool) Settings {
	return Settings{Policy: p, Providers: map[string]Endpoint{
		"or": {BaseURL: "https://openrouter.ai/api/v1", Models: map[string]ModelOptions{"m1": {Route: route, Only: only}}},
	}}
}

func TestPolicy(t *testing.T) {
	cases := []struct {
		name   string
		p      Policy
		model  string
		route  string
		only   bool
		refuse bool
	}{
		{"empty allows all", Policy{}, "anything", "", false, false},
		{"allowed", Policy{Models: []string{"m1"}, Providers: []string{"r1"}}, "m1", "r1", true, false},
		{"model refused", Policy{Models: []string{"m1"}}, "m2", "", false, true},
		{"provider refused", Policy{Providers: []string{"r1"}}, "m1", "r2", true, true},
		{"unrouted refused", Policy{Providers: []string{"r1"}}, "m1", "", true, true},
		{"unpinned refused", Policy{Providers: []string{"r1"}}, "m1", "r1", false, true},
	}
	for _, c := range cases {
		_, err := policySettings(c.p, c.route, c.only).Provider("or", c.model)
		if got := errors.Is(err, ErrPolicy); got != c.refuse {
			t.Errorf("%s: refused=%v want %v (%v)", c.name, got, c.refuse, err)
		}
	}
}

func TestPolicyDisablesFreeFirst(t *testing.T) {
	m, err := policySettings(Policy{Models: []string{"m1"}}, "", false).NewFreeFirstClient("or", "m1")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.(*Client); !ok {
		t.Fatalf("got %T, want the plain client", m)
	}
}

func TestRecordToFSSink(t *testing.T) {
	s := records.Config{Dir: t.TempDir()}.NewSink(t.TempDir())
	r := Record{Agent: "a", Host: "h", Model: "m1", Start: time.Unix(0, 0)}
	if err := r.Write(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	names, err := s.List(context.Background(), "records/a/")
	if err != nil || len(names) != 1 || names[0] != r.Name() {
		t.Fatalf("list = %v, %v", names, err)
	}
	if (records.Config{}).NewSink(t.TempDir()) != nil || (Record{}).Write(context.Background(), nil) != nil {
		t.Fatal("empty sink config must be a no-op")
	}
}
