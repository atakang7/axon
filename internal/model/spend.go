package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// ErrBudget is returned when an agent's spend reached its cap.
var ErrBudget = errors.New("axon: budget reached")

// Spend counts what this process spends and refuses calls once prior+spent
// reaches the cap. A nil Spend counts nothing and refuses nothing.
type Spend struct {
	mu         sync.Mutex
	cap, prior float64
	spent      float64
}

// NewSpend starts a meter with what was already spent today.
func NewSpend(cap, prior float64) *Spend { return &Spend{cap: cap, prior: prior} }

// Spent is what this process has spent.
func (m *Spend) Spent() float64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.spent
}

func (m *Spend) add(c float64) { m.mu.Lock(); m.spent += c; m.mu.Unlock() }

func (m *Spend) check() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cap > 0 && m.prior+m.spent >= m.cap {
		return fmt.Errorf("%w: $%.4f of $%g today", ErrBudget, m.prior+m.spent, m.cap)
	}
	return nil
}

// Wrap makes model count its cost here and refuse once the cap is reached.
func (m *Spend) Wrap(model Model) Model {
	if m == nil || model == nil {
		return model
	}
	return &metered{m: m, inner: model}
}

type metered struct {
	m     *Spend
	inner Model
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
