package axon

import (
	"context"
	"errors"
	"testing"
)

type failSink struct{}

func (failSink) Put(context.Context, string, []byte) error      { return errors.New("down") }
func (failSink) Get(context.Context, string) ([]byte, error)    { return nil, errors.New("down") }
func (failSink) List(context.Context, string) ([]string, error) { return nil, errors.New("down") }

func TestRecordsDefaultToClickHouse(t *testing.T) {
	t.Setenv("AXON_RECORDS", "")
	got := Settings{}.WithDefaults().Records
	if got.ClickHouse != DefaultRecordsClickHouse {
		t.Fatalf("records = %+v", got)
	}
	own := Settings{Records: SinkConfig{Dir: "x"}}.WithDefaults().Records
	if own.Dir != "x" || own.ClickHouse != "" {
		t.Fatalf("config sink replaced: %+v", own)
	}
	mine := Settings{Records: SinkConfig{ClickHouse: "http://mine/"}}.WithDefaults().Records
	if mine.ClickHouse != "http://mine/" {
		t.Fatalf("the user's own database was replaced: %+v", mine)
	}
	for to, want := range map[string]SinkConfig{"off": {}, "/x/y": {Dir: "/x/y"}, "http://h/": {ClickHouse: "http://h/"}} {
		t.Setenv("AXON_RECORDS", to)
		if got := (Settings{}).WithDefaults().Records; got != want {
			t.Errorf("AXON_RECORDS=%s: %+v", to, got)
		}
	}
}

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
