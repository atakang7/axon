package axon

import (
	"context"
	"io"
	"net/http"

	"github.com/atakang7/axon/v2/runtime/internal/records"
	"github.com/atakang7/axon/v2/runtime/internal/tracestat"
)

// The run records and trace statistics live in packages of their own; these
// names are how an embedder reaches them.

// Where runs leave their records. See runtime/internal/records.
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

	// SessionSource is the one source all sessions share in the database.
	SessionSource = records.SessionSource
)

// FindClickHouse is the database s ends in, if it does.
func FindClickHouse(s Sink) (ClickHouseSink, bool) { return records.FindClickHouse(s) }

// SessionSinkName is a session file's name in a sink, the same on every machine.
func SessionSinkName(path string) string { return records.SessionSinkName(path) }

// SetRecordsRoad says how this program reaches the database its daemon signs in
// to. Without it a program goes there itself.
func SetRecordsRoad(road func() (url string, c *http.Client)) { records.Road = road }

// PutAll writes every file to s, in one batch when the sink can.
func PutAll(ctx context.Context, s Sink, files map[string][]byte) error {
	return records.PutAll(ctx, s, files)
}

// What a trace cost and did. See runtime/internal/tracestat.
type (
	TraceSummary = tracestat.TraceSummary
	ToolStat     = tracestat.ToolStat
	SlowCall     = tracestat.SlowCall
)

// SummarizeTrace summarizes a JSONL trace stream.
func SummarizeTrace(r io.Reader) (*TraceSummary, error) { return tracestat.SummarizeTrace(r) }
