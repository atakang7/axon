package records

import (
	"context"
	"errors"
	"testing"
)

type failSink struct{}

func (failSink) Put(context.Context, string, []byte) error      { return errors.New("down") }
func (failSink) Get(context.Context, string) ([]byte, error)    { return nil, errors.New("down") }
func (failSink) List(context.Context, string) ([]string, error) { return nil, errors.New("down") }

func TestFallbackSinkWritesLocallyWhenRemoteFails(t *testing.T) {
	local := FSSink{Root: t.TempDir()}
	s := fallbackSink{remote: failSink{}, local: local}
	if err := s.Put(context.Background(), "a/b.json", []byte("1")); err != nil {
		t.Fatal(err)
	}
	b, err := s.Get(context.Background(), "a/b.json")
	if err != nil || string(b) != "1" {
		t.Fatalf("get = %q, %v", b, err)
	}
	names, _ := s.List(context.Background(), "a/")
	if len(names) != 1 {
		t.Fatalf("list = %v", names)
	}
}
