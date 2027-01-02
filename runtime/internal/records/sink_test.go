package records

import (
	"context"
	"errors"
	"testing"
	"time"
)

type failSink struct{}

func (failSink) Put(context.Context, string, []byte) error      { return errors.New("down") }
func (failSink) Get(context.Context, string) ([]byte, error)    { return nil, errors.New("down") }
func (failSink) List(context.Context, string) ([]string, error) { return nil, errors.New("down") }

func TestFallbackSinkWritesLocallyWhenRemoteFails(t *testing.T) {
	local := FSSink{Root: t.TempDir()}
	s := fallbackSink{failSink{}, local}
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

func TestRecordToFSSink(t *testing.T) {
	s := SinkConfig{Dir: t.TempDir()}.NewSink()
	r := Record{Agent: "a", Host: "h", Model: "m1", Start: time.Unix(0, 0)}
	if err := r.Write(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	names, err := s.List(context.Background(), "records/a/")
	if err != nil || len(names) != 1 || names[0] != r.Name() {
		t.Fatalf("list = %v, %v", names, err)
	}
	if (SinkConfig{}).NewSink() != nil || (Record{}).Write(context.Background(), nil) != nil {
		t.Fatal("empty sink config must be a no-op")
	}
}
