package store

import (
	"context"
	"errors"
	"testing"

	"github.com/atakang7/axon/v2/internal/node"
)

func TestFSSinkRoundTripAndPathConfinement(t *testing.T) {
	ctx := context.Background()
	s := FSSink{Root: t.TempDir()}

	if err := s.Put(ctx, "runs/a.json", []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := s.Get(ctx, "runs/a.json")
	if err != nil || string(got) != `{"ok":true}` {
		t.Fatalf("Get = (%q, %v)", got, err)
	}
	list, err := s.List(ctx, "runs/")
	if err != nil || len(list) != 1 || list[0] != "runs/a.json" {
		t.Fatalf("List = (%v, %v)", list, err)
	}
	if err := s.Put(ctx, "../../escape.txt", []byte("bad")); !errors.Is(err, node.ErrPathEscape) {
		t.Fatalf("escape err = %v, want ErrPathEscape", err)
	}
}

type failingSink struct{}

func (failingSink) Put(context.Context, string, []byte) error      { return errors.New("offline") }
func (failingSink) Get(context.Context, string) ([]byte, error)    { return nil, errors.New("offline") }
func (failingSink) List(context.Context, string) ([]string, error) { return nil, errors.New("offline") }

func TestFallbackAndPrefixSink(t *testing.T) {
	ctx := context.Background()
	local := NewMemorySink()
	s := PrefixSink{Prefix: "runs", Inner: FallbackSink{Remote: failingSink{}, Local: local}}

	if err := s.Put(ctx, "s1.json", []byte("hello")); err != nil {
		t.Fatalf("Put: %v", err)
	}
	got, err := s.Get(ctx, "s1.json")
	if err != nil || string(got) != "hello" {
		t.Fatalf("Get = (%q, %v)", got, err)
	}
	list, err := s.List(ctx, "")
	if err != nil || len(list) != 1 || list[0] != "s1.json" {
		t.Fatalf("List = (%v, %v)", list, err)
	}
}
