package axon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// ErrBudget is returned when an agent's spend reached its cap.
var ErrBudget = errors.New("axon: budget reached")

// Budget caps spend per agent per UTC day. axon holds no amounts: the
// deployer injects them. An empty Budget caps nothing; once any amount is set,
// an agent with no amount of its own (and no DailyUSD) may not call a model.
type Budget struct {
	DailyUSD float64            `yaml:"daily_usd"` // every agent not listed below
	Agents   map[string]float64 `yaml:"agents"`    // agent name -> daily USD
}

// Active reports whether any amount is set.
func (b Budget) Active() bool { return b.DailyUSD > 0 || len(b.Agents) > 0 }

// For is the daily cap for agent (0 = none set).
func (b Budget) For(agent string) float64 {
	if v, ok := b.Agents[agent]; ok {
		return v
	}
	return b.DailyUSD
}

// Meter counts what this process spends and refuses calls once prior+spent
// reaches the cap. A nil Meter counts nothing and refuses nothing.
type Meter struct {
	mu         sync.Mutex
	cap, prior float64
	spent      float64
}

// NewMeter starts a meter with what was already spent today.
func NewMeter(cap, prior float64) *Meter { return &Meter{cap: cap, prior: prior} }

// Spent is what this process has spent.
func (m *Meter) Spent() float64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.spent
}

func (m *Meter) add(c float64) { m.mu.Lock(); m.spent += c; m.mu.Unlock() }

func (m *Meter) check() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cap > 0 && m.prior+m.spent >= m.cap {
		return fmt.Errorf("%w: $%.4f of $%g today", ErrBudget, m.prior+m.spent, m.cap)
	}
	return nil
}

// Wrap makes model count its cost here and refuse once the cap is reached.
func (m *Meter) Wrap(model Model) Model {
	if m == nil || model == nil {
		return model
	}
	return &metered{m: m, inner: model}
}

type metered struct {
	m     *Meter
	inner Model
}

func (w *metered) Model() string {
	if info, ok := w.inner.(ModelInfo); ok {
		return info.Model()
	}
	return ""
}

func (w *metered) AcceptsImages() bool {
	if info, ok := w.inner.(ModelInfo); ok {
		return info.AcceptsImages()
	}
	return false
}

func (w *metered) Complete(ctx context.Context, req Request) (*Msg, error) {
	if err := w.m.check(); err != nil {
		return nil, err
	}
	next := req.Stream.Usage
	req.Stream.Usage = func(p, c int, cost float64) {
		w.m.add(cost)
		if next != nil {
			next(p, c, cost)
		}
	}
	return w.inner.Complete(ctx, req)
}

// SpentToday sums the cost of agent's records in s for day's UTC date.
func SpentToday(ctx context.Context, s Sink, agent string, day time.Time) (float64, error) {
	names, err := s.List(ctx, "records/"+agent+"/")
	if err != nil {
		return 0, err
	}
	stamp := day.UTC().Format("20060102")
	var sum float64
	for _, n := range names {
		if !strings.HasPrefix(n[strings.LastIndex(n, "/")+1:], stamp) {
			continue
		}
		data, err := s.Get(ctx, n)
		if err != nil {
			return 0, err
		}
		var r Record
		if json.Unmarshal(data, &r) == nil && r.Agent == agent {
			sum += r.Cost
		}
	}
	return sum, nil
}
