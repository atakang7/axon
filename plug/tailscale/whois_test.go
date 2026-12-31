package tailscale

import (
	"context"
	"errors"
	"testing"
)

func TestWhoIsAsksOncePerPeer(t *testing.T) {
	asked := 0
	l := lookup{ask: func(_ context.Context, ip string) ([]byte, error) {
		asked++
		if ip == "100.66.6.6" {
			return nil, errors.New("peer not found")
		}
		return []byte(`{"Node":{"Name":"lab.ts.net."},"UserProfile":{"LoginName":"me@example.com"}}`), nil
	}}
	for range 2 {
		if who, err := l.whoIs(t.Context(), "100.64.0.2:5"); err != nil || who != "me@example.com" {
			t.Fatalf("(%q, %v)", who, err)
		}
		if _, err := l.whoIs(t.Context(), "100.66.6.6:5"); err == nil {
			t.Fatal("an unknown address was given an identity")
		}
	}
	if asked != 2 {
		t.Fatalf("asked %d times, want once per address", asked)
	}
}

func TestWhoIsForgetsNothingWhenTheCallerLeaves(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	l := lookup{ask: func(context.Context, string) ([]byte, error) { cancel(); return nil, context.Canceled }}
	if _, err := l.whoIs(ctx, "100.64.0.2:5"); err == nil {
		t.Fatal("no error")
	}
	if len(l.known) != 0 {
		t.Fatal("a caller that left marked the peer unknown")
	}
}

func TestSubjectNeedsAnIdentity(t *testing.T) {
	for raw, want := range map[string]string{
		`{"Node":{"Name":"lab.ts.net."}}`: "lab.ts.net.", `{}`: "", `peer not found`: "",
	} {
		if got, err := subject([]byte(raw)); got != want || (err == nil) != (want != "") {
			t.Errorf("%s: (%q, %v)", raw, got, err)
		}
	}
}
