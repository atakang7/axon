package axon

import (
	"errors"
	"testing"
)

func policySettings(p Policy, route string, only bool) Settings {
	return Settings{
		ModelPlugs: []ModelPlug{testCatalogPlug{name: "or", host: "provider.example"}},
		Policy:     p,
		Providers: map[string]Endpoint{
			"or": {BaseURL: "https://provider.example/api/v1", Models: map[string]ModelOptions{"m1": {Route: route, Only: only}}},
		},
	}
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

func TestPolicyPassesPolicyActiveToModelPlug(t *testing.T) {
	var sawPolicy bool
	plug := testCatalogPlug{
		name: "or",
		host: "provider.example",
		onBuild: func(b ModelBuild) {
			sawPolicy = b.PolicyActive
		},
	}
	s := policySettings(Policy{Models: []string{"m1"}}, "", false)
	s.ModelPlugs = []ModelPlug{plug}
	if _, err := s.NewModel("or", "m1", true); err != nil {
		t.Fatal(err)
	}
	if !sawPolicy {
		t.Fatal("ModelPlug did not receive PolicyActive=true")
	}
}

func TestRecordsDefaultToClickHouse(t *testing.T) {
	got := Settings{}.WithDefaults().Records
	if got.ClickHouse != DefaultRecordsClickHouse {
		t.Fatalf("records = %+v", got)
	}
	own := Settings{Records: SinkConfig{Dir: "x"}}.WithDefaults().Records
	if own.Dir != "x" || own.ClickHouse != "" {
		t.Fatalf("config sink replaced: %+v", own)
	}
}
