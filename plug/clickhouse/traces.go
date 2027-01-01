package clickhouse

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/records"
	"github.com/atakang7/axon/v2/internal/tracefile"
	axon "github.com/atakang7/axon/v2/runtime"
)

func init() { axon.RegisterTraces("clickhouse", openTraces) }

const (
	// localTraces is how long a file the database has stays here too, where
	// the maps read it.
	localTraces = 14 * 24 * time.Hour
	// traceBatch is about how many bytes of spans go in one insert.
	traceBatch = 4 << 20
)

// traceStore writes spans to a file and sends that file to the database in the
// background, so a database that is away costs an agent nothing.
type traceStore struct {
	*tracefile.File
	db   records.ClickHouseSink
	tell func(string)

	sending sync.Mutex

	mu     sync.Mutex
	timer  *time.Timer
	said   bool
	closed bool
}

func openTraces(o axon.TraceOpen) (axon.TraceStore, error) {
	if o.Settings.Traces.Keep > 0 {
		return nil, errors.New("storage.traces: clickhouse keeps traces until you delete them there; keep: must be forever")
	}
	file, err := tracefile.Create(o.Tell)
	if err != nil {
		return nil, err
	}
	// Before the first span: a file with a note is one the database is owed.
	if err := noteSent(file.String(), 0); err != nil {
		_ = file.Close()
		return nil, err
	}
	tracefile.Clean(time.Now().Add(-localTraces), func(path string) bool {
		sent, noted := sentUpTo(path)
		info, err := os.Stat(path)
		if err != nil || !noted {
			return !tracefile.Spans(path) // from before spans, or kept by the file plug
		}
		if sent < info.Size() {
			return false
		}
		_ = os.Remove(path + sentNote)
		return true
	})
	db, ok := database(o.Settings)
	if !ok {
		return file, nil
	}
	s := &traceStore{File: file, db: db, tell: o.Tell}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.timer = time.AfterFunc(Delay, func() { s.send(true) }) // also what others left
	return s, nil
}

func (s *traceStore) Write(span axon.Span) {
	s.File.Write(span)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.arm()
}

// arm sends what was written in a moment. The caller holds mu.
func (s *traceStore) arm() {
	if s.timer == nil && !s.closed {
		s.timer = time.AfterFunc(Delay, func() { s.send(false) })
	}
}

func (s *traceStore) send(others bool) {
	s.sending.Lock()
	defer s.sending.Unlock()
	s.mu.Lock()
	s.timer = nil
	s.mu.Unlock()
	err := sendTraces(s.db, s.String())
	if err == nil && others {
		err = sendLeftTraces(s.db)
	}
	if err == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.arm()
	if !s.said && !s.closed {
		s.said = true
		s.tell("traces wait on this machine until the database is back: " + err.Error())
	}
}

// Close leaves the rest to Later, so that ending never waits for the network.
func (s *traceStore) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
	err := s.File.Close()
	if !owedTraces(s.String()) {
		return err
	}
	if Later != nil {
		return errors.Join(err, Later(s.String()))
	}
	return errors.Join(err, sendTraces(s.db, s.String()))
}

// sentNote is the file beside a trace file that says how many of its bytes the
// database has.
const sentNote = ".sent"

func noteSent(path string, n int64) error {
	return atomicfile.Write(path+sentNote, []byte(strconv.FormatInt(n, 10)), 0o600)
}

func sentUpTo(path string) (n int64, noted bool) {
	b, err := os.ReadFile(path + sentNote)
	if err != nil {
		return 0, false
	}
	n, err = strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n, err == nil
}

func owedTraces(path string) bool {
	sent, noted := sentUpTo(path)
	info, err := os.Stat(path)
	return noted && err == nil && sent < info.Size()
}

// sendLeftTraces sends what processes that are gone could not: an agent run as
// a command is stopped together with whatever it left to send its spans.
func sendLeftTraces(db records.ClickHouseSink) error {
	dir, err := tracefile.Dir()
	if err != nil {
		return err
	}
	notes, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"+sentNote))
	for _, note := range notes {
		path := strings.TrimSuffix(note, sentNote)
		if tracefile.Live(path) || !owedTraces(path) {
			continue
		}
		if err := sendTraces(db, path); err != nil {
			return err
		}
	}
	return nil
}

// sendTraces sends what the database does not have of a trace file. A span
// has its own name there, so one sent twice is still one.
func sendTraces(db records.ClickHouseSink, path string) error {
	sent, noted := sentUpTo(path)
	if !noted {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Seek(sent, io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReaderSize(f, 1<<20)
	for done := false; !done; {
		rows, size := map[string][]byte{}, int64(0)
		for size < traceBatch {
			line, err := r.ReadBytes('\n')
			if err != nil { // the end, or a line still being written
				done = true
				break
			}
			size += int64(len(line))
			var span struct {
				TraceID string    `json:"trace_id"`
				SpanID  string    `json:"span_id"`
				Start   time.Time `json:"start_time"`
			}
			if json.Unmarshal(line, &span) != nil || span.SpanID == "" {
				continue // cut off by a crash
			}
			name := fmt.Sprintf("traces/%s/%s/%s.json", span.Start.UTC().Format("2006/01/02"), span.TraceID, span.SpanID)
			rows[name] = bytes.TrimSpace(line)
		}
		if len(rows) > 0 {
			ctx, cancel := context.WithTimeout(context.Background(), copyWait)
			err := db.PutAll(ctx, rows)
			cancel()
			if err != nil {
				return err
			}
		}
		if size > 0 {
			sent += size
			if err := noteSent(path, sent); err != nil {
				return err
			}
		}
	}
	return nil
}
