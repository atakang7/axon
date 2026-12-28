package axon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/records"
)

type costModel float64

func (c costModel) Complete(_ context.Context, req Request) (*Msg, error) {
	if req.Stream.Usage != nil {
		req.Stream.Usage(1, 1, float64(c))
	}
	return &Msg{}, nil
}

func TestMeterCapsAcrossRuns(t *testing.T) {
	ctx := context.Background()
	sink := records.FSSink{Root: t.TempDir()}
	day := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	// earlier runs today ($0.30) and yesterday ($5, must not count), another agent ($5, must not count)
	for _, r := range []Record{
		{Agent: "a", Host: "h", Start: day.Add(-time.Hour), Cost: 0.3},
		{Agent: "a", Host: "h", Start: day.Add(-24 * time.Hour), Cost: 5},
		{Agent: "b", Host: "h", Start: day, Cost: 5},
	} {
		if err := r.Write(ctx, sink); err != nil {
			t.Fatal(err)
		}
	}
	b := Budget{DailyUSD: 9, Agents: map[string]float64{"a": 0.5}}
	prior, err := SpentToday(ctx, sink, "a", day)
	if err != nil || prior < 0.29 || prior > 0.31 {
		t.Fatalf("prior = %v, %v", prior, err)
	}
	m := NewMeter(b.For("a"), prior)
	model := m.Wrap(costModel(0.15))
	for i := 0; i < 2; i++ { // 0.30 -> 0.45 -> 0.60
		if _, err := model.Complete(ctx, Request{}); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}
	if _, err := model.Complete(ctx, Request{}); !errors.Is(err, ErrBudget) {
		t.Fatalf("third call: %v, want ErrBudget", err)
	}
	if s := m.Spent(); s < 0.29 || s > 0.31 {
		t.Fatalf("spent = %v", s)
	}
	if b.For("other") != 9 {
		t.Fatal("default cap")
	}
	var nilMeter *Meter
	if nilMeter.Wrap(model) != model || nilMeter.Spent() != 0 {
		t.Fatal("nil meter must be a no-op")
	}
}

func TestSinkPath(t *testing.T) {
	ctx, root := context.Background(), t.TempDir()
	s := records.Config{Dir: root, Path: "runs"}.NewSink(t.TempDir())
	r := Record{Agent: "a", Host: "h", Start: time.Now(), Cost: 0.1}
	if err := r.Write(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := (records.FSSink{Root: root}).Get(ctx, "runs/"+r.Name()); err != nil {
		t.Fatalf("not under runs/: %v", err)
	}
	if got, _ := SpentToday(ctx, s, "a", time.Now()); got != 0.1 {
		t.Fatalf("spent = %v", got)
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
