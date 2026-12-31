package axon

import (
	"context"
	"io"

	"github.com/atakang7/axon/v2/internal/records"
	"github.com/atakang7/axon/v2/internal/tracestat"
)

// The run records and trace statistics live in packages of their own; these
// names are how an embedder reaches them.

// Where runs leave their records. See internal/records.
type (
	Sink           = records.Sink
	SinkConfig     = records.SinkConfig
	FSSink         = records.FSSink
	GitSink        = records.GitSink
	ClickHouseSink = records.ClickHouseSink
	Record         = records.Record
)

const (
	DefaultRecordsRepo       = records.DefaultRecordsRepo
	DefaultRecordsPath       = records.DefaultRecordsPath
	DefaultRecordsClickHouse = records.DefaultRecordsClickHouse
)

// PutAll writes every file to s, in one batch when the sink can.
func PutAll(ctx context.Context, s Sink, files map[string][]byte) error {
	return records.PutAll(ctx, s, files)
}

// SessionSinkName is the name a session file has in the sink.
func SessionSinkName(path string) string { return records.SessionSinkName(path) }

// PullSessions copies sessions newer than the last pull from s into dir.
func PullSessions(ctx context.Context, s Sink, dir, skip string) (int, error) {
	return records.PullSessions(ctx, s, dir, skip)
}

// What a trace cost and did. See internal/tracestat.
type (
	TraceSummary = tracestat.TraceSummary
	ToolStat     = tracestat.ToolStat
	SlowCall     = tracestat.SlowCall
)

// SummarizeTrace summarizes a JSONL trace stream.
func SummarizeTrace(r io.Reader) (*TraceSummary, error) { return tracestat.SummarizeTrace(r) }

// SummarizeTraceFile summarizes a JSONL trace file.
func SummarizeTraceFile(path string) (*TraceSummary, error) {
	return tracestat.SummarizeTraceFile(path)
}
