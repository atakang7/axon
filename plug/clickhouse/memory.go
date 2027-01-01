package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/records"
	"github.com/atakang7/axon/v2/plug/files"
	axon "github.com/atakang7/axon/v2/runtime"
)

// memoryWait is how long an agent waits for its memory before it goes on
// without it.
const memoryWait = 3 * time.Second

const memoryPrefix = "memory/"

func init() {
	axon.RegisterMemory("clickhouse", func(o axon.MemoryOpen) (axon.MemoryLog, error) {
		old := files.Memory(files.MemoryPath(o.Settings))
		db, ok := database(o.Settings)
		if !ok {
			return old, nil
		}
		return &memory{db: db, old: old, tell: o.Tell}, nil
	})
}

// memory is an axon.MemoryLog that every machine shares: one row per record.
type memory struct {
	db   records.ClickHouseSink
	old  files.Memory // what this machine remembered on its own
	tell func(string)
	said sync.Once
}

func (m *memory) String() string { return m.db.URL }

// Load also brings over what this machine remembered on its own before.
func (m *memory) Load(ctx context.Context) ([]axon.MemoryRecord, error) {
	ctx, cancel := context.WithTimeout(ctx, memoryWait)
	defer cancel()
	out, err := m.db.Query(ctx, `SELECT argMax(body, updated) AS body FROM ailog.files WHERE startsWith(path, {p:String}) GROUP BY path ORDER BY path FORMAT JSONEachRow`,
		map[string]string{"p": memoryPrefix}, nil)
	if err != nil {
		return nil, m.away(err)
	}
	var recs []axon.MemoryRecord
	known := map[string]bool{}
	for line := range bytes.Lines(out) {
		var row struct{ Body string }
		var r axon.MemoryRecord
		if json.Unmarshal(line, &row) != nil || json.Unmarshal([]byte(row.Body), &r) != nil || r.ID == "" {
			continue
		}
		known[r.ID] = true
		recs = append(recs, r)
	}
	old, err := m.old.Load(ctx)
	if err != nil {
		return nil, err
	}
	var missing []axon.MemoryRecord
	for _, r := range old {
		if !known[r.ID] {
			missing = append(missing, r)
		}
	}
	if len(missing) > 0 {
		_ = m.Write(ctx, missing...) // still missing next time, so tried again
	}
	return append(recs, missing...), nil
}

func (m *memory) Write(ctx context.Context, recs ...axon.MemoryRecord) error {
	ctx, cancel := context.WithTimeout(ctx, memoryWait)
	defer cancel()
	rows := map[string][]byte{}
	for _, r := range recs {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		rows[memoryPrefix+r.ID+".json"] = b
	}
	if err := m.db.PutAll(ctx, rows); err != nil {
		return m.away(err)
	}
	return nil
}

func (m *memory) away(err error) error {
	m.said.Do(func() { m.tell("Memory can't be reached; the work goes on without it.") })
	return axon.MemoryAway{Err: err}
}
