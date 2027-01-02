// Package records leaves what each run did in a sink: files, a git repo or ClickHouse.
package records

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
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
func (r Record) Write(ctx context.Context, s Sink) error {
	if s == nil {
		return nil
	}
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return s.Put(ctx, r.Name(), data)
}
