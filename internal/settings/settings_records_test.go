package settings

import (
	"testing"

	"github.com/atakang7/axon/v2/internal/records"
)

func TestRecordsDefaultToClickHouse(t *testing.T) {
	t.Setenv("AXON_RECORDS", "")
	got := Settings{}.WithDefaults().Records
	if got.ClickHouse != records.DefaultRecordsClickHouse {
		t.Fatalf("records = %+v", got)
	}
	own := Settings{Records: records.Config{Dir: "x"}}.WithDefaults().Records
	if own.Dir != "x" || own.ClickHouse != "" {
		t.Fatalf("config sink replaced: %+v", own)
	}
	mine := Settings{Records: records.Config{ClickHouse: "http://mine/"}}.WithDefaults().Records
	if mine.ClickHouse != "http://mine/" {
		t.Fatalf("the user's own database was replaced: %+v", mine)
	}
	for to, want := range map[string]records.Config{"off": {}, "/x/y": {Dir: "/x/y"}, "http://h/": {ClickHouse: "http://h/"}} {
		t.Setenv("AXON_RECORDS", to)
		if got := (Settings{}).WithDefaults().Records; got != want {
			t.Errorf("AXON_RECORDS=%s: %+v", to, got)
		}
	}
}
