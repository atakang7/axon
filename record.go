package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/records"
)

// Record is the one shape every run leaves behind: who ran, on what, and
// where its output went.
type Record struct {
	Agent    string    `json:"agent"`
	Host     string    `json:"host"`
	Version  string    `json:"version"`
	Provider string    `json:"provider"`
	Model    string    `json:"model"`
	Route    string    `json:"route,omitempty"`
	Cwd      string    `json:"cwd"`
	Session  string    `json:"session,omitempty"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	Cost     float64   `json:"cost"` // USD this run spent
	Error    string    `json:"error,omitempty"`
}

// Name is the record's path in a sink: records/<agent>/<host>/<start>.json.
func (r Record) Name() string {
	return fmt.Sprintf("records/%s/%s/%s.json", r.Agent, r.Host, r.Start.UTC().Format("20060102T150405.000Z"))
}

// Write puts r into s. A nil sink is a no-op.
func (r Record) Write(ctx context.Context, s records.Sink) error {
	if s == nil {
		return nil
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return s.Put(ctx, r.Name(), data)
}

// SpentToday sums the cost of agent's records in s for day's UTC date.
func SpentToday(ctx context.Context, s records.Sink, agent string, day time.Time) (float64, error) {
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
