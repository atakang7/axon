package state

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/records"
)

// DefaultTable is the ClickHouse table holding append-only agent state rows.
const DefaultTable = "ailog.agent_state"

const chTimeLayout = "2006-01-02 15:04:05.000"

// CreateTableSQL returns the exact ClickHouse DDL for the agent state table.
// ReplacingMergeTree ordered by (agent_id, seq) ensures duplicate deliveries of
// the same (agent_id, seq) collapse to one row while preserving full history.
func CreateTableSQL(table string) string {
	if table == "" {
		table = DefaultTable
	}
	return fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
	agent_id        String,
	machine         String,
	session_id      String,
	agent_name      String,
	app             String,
	state           LowCardinality(String),
	step            String,
	step_started_at DateTime64(3, 'UTC'),
	question_id     String,
	question        String,
	reason          String,
	trace_id        String,
	at              DateTime64(3, 'UTC'),
	seq             UInt64,
	recorded_at     DateTime64(3, 'UTC') DEFAULT now64(3)
)
ENGINE = ReplacingMergeTree()
ORDER BY (agent_id, seq)`, table)
}

// ClickHouseStore reads and writes agent state rows in ClickHouse.
// It uses ailog.agent_state when the database user can create/access it, and
// seamlessly falls back to ailog.files (prefix "state/") if CREATE TABLE is
// denied, so no manual database setup is ever required.
type ClickHouseStore struct {
	DB    records.ClickHouseSink
	Table string

	mu          sync.Mutex
	modeChecked bool
	useFiles    bool
}

const stateFilesPrefix = "state/"

func (s *ClickHouseStore) table() string {
	if s.Table != "" {
		return s.Table
	}
	return DefaultTable
}

func (s *ClickHouseStore) usingFiles(ctx context.Context) bool {
	s.mu.Lock()
	if s.modeChecked {
		u := s.useFiles
		s.mu.Unlock()
		return u
	}
	s.mu.Unlock()

	err := s.EnsureTable(ctx)
	useFiles := false
	if err != nil {
		low := strings.ToLower(err.Error())
		if strings.Contains(low, "not enough privileges") ||
			strings.Contains(low, "access_denied") ||
			strings.Contains(low, "readonly") ||
			strings.Contains(low, "403") ||
			strings.Contains(low, "unknown_table") ||
			strings.Contains(low, "code: 497") {
			useFiles = true
		}
	}
	s.mu.Lock()
	if err == nil || useFiles {
		s.modeChecked = true
		s.useFiles = useFiles
	}
	s.mu.Unlock()
	return useFiles
}

// EnsureTable creates the state table if it does not already exist.
func (s *ClickHouseStore) EnsureTable(ctx context.Context) error {
	_, err := s.DB.Query(ctx, CreateTableSQL(s.table()), nil, nil)
	return err
}

// wireRow is the JSONEachRow payload sent to and read from ClickHouse.
type wireRow struct {
	AgentID       string `json:"agent_id"`
	Machine       string `json:"machine"`
	SessionID     string `json:"session_id"`
	AgentName     string `json:"agent_name"`
	App           string `json:"app"`
	State         string `json:"state"`
	Step          string `json:"step"`
	StepStartedAt string `json:"step_started_at"`
	QuestionID    string `json:"question_id"`
	Question      string `json:"question"`
	Reason        string `json:"reason"`
	TraceID       string `json:"trace_id"`
	At            string `json:"at"`
	Seq           any    `json:"seq"` // ClickHouse JSONEachRow encodes UInt64 as string
	RecordedAt    string `json:"recorded_at,omitempty"`
}

func formatCHTime(t time.Time) string {
	if t.IsZero() {
		return "1970-01-01 00:00:00.000"
	}
	return t.UTC().Format(chTimeLayout)
}

func parseCHTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "1970-01-01 00:00:00") {
		return time.Time{}
	}
	for _, layout := range []string{chTimeLayout, time.RFC3339Nano, "2006-01-02 15:04:05"} {
		if t, err := time.ParseInLocation(layout, s, time.UTC); err == nil {
			return t
		}
	}
	return time.Time{}
}

func parseUInt64(v any) uint64 {
	switch x := v.(type) {
	case float64:
		if x < 0 {
			return 0
		}
		return uint64(x)
	case uint64:
		return x
	case int64:
		if x < 0 {
			return 0
		}
		return uint64(x)
	case string:
		n, _ := strconv.ParseUint(strings.TrimSpace(x), 10, 64)
		return n
	case json.Number:
		n, _ := strconv.ParseUint(x.String(), 10, 64)
		return n
	}
	return 0
}

func toWire(r Row) wireRow {
	return wireRow{
		AgentID:       r.AgentID,
		Machine:       r.Machine,
		SessionID:     r.SessionID,
		AgentName:     r.AgentName,
		App:           r.App,
		State:         string(r.State),
		Step:          r.Step,
		StepStartedAt: formatCHTime(r.StepStartedAt),
		QuestionID:    r.QuestionID,
		Question:      r.Question,
		Reason:        r.Reason,
		TraceID:       r.TraceID,
		At:            formatCHTime(r.At),
		Seq:           r.Seq,
	}
}

func fromWire(w wireRow) Row {
	return Row{
		AgentID:       w.AgentID,
		Machine:       w.Machine,
		SessionID:     w.SessionID,
		AgentName:     w.AgentName,
		App:           w.App,
		State:         State(w.State),
		Step:          w.Step,
		StepStartedAt: parseCHTime(w.StepStartedAt),
		QuestionID:    w.QuestionID,
		Question:      w.Question,
		Reason:        w.Reason,
		TraceID:       w.TraceID,
		At:            parseCHTime(w.At),
		Seq:           parseUInt64(w.Seq),
		RecordedAt:    parseCHTime(w.RecordedAt),
	}
}

// Insert appends rows to ClickHouse in one HTTP request.
func (s *ClickHouseStore) Insert(ctx context.Context, rows []Row) error {
	if len(rows) == 0 {
		return nil
	}
	if s.usingFiles(ctx) {
		return s.insertFiles(ctx, rows)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, r := range rows {
		if err := enc.Encode(toWire(r)); err != nil {
			return err
		}
	}
	q := fmt.Sprintf(
		"INSERT INTO %s (agent_id, machine, session_id, agent_name, app, state, step, step_started_at, question_id, question, reason, trace_id, at, seq) FORMAT JSONEachRow",
		s.table(),
	)
	_, err := s.DB.Query(ctx, q, nil, buf.Bytes())
	return err
}

func (s *ClickHouseStore) insertFiles(ctx context.Context, rows []Row) error {
	files := make(map[string][]byte, len(rows))
	for _, r := range rows {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		// Zero-padded 20-digit seq sorts lexicographically identically to numeric seq.
		path := fmt.Sprintf("%s%s/%020d", stateFilesPrefix, url.PathEscape(r.AgentID), r.Seq)
		files[path] = b
	}
	return s.DB.PutAll(ctx, files)
}

// StateNowQuery returns the single SQL query that fetches the latest row (by
// highest seq) for every agent and daemon heartbeat across all machines.
func StateNowQuery(table string) string {
	if table == "" {
		table = DefaultTable
	}
	return fmt.Sprintf(`SELECT
	agent_id,
	argMax(machine, seq) AS machine,
	argMax(session_id, seq) AS session_id,
	argMax(agent_name, seq) AS agent_name,
	argMax(app, seq) AS app,
	argMax(state, seq) AS state,
	argMax(step, seq) AS step,
	argMax(step_started_at, seq) AS step_started_at,
	argMax(question_id, seq) AS question_id,
	argMax(question, seq) AS question,
	argMax(reason, seq) AS reason,
	argMax(trace_id, seq) AS trace_id,
	argMax(at, seq) AS at,
	max(seq) AS seq,
	argMax(recorded_at, seq) AS recorded_at
FROM %s
GROUP BY agent_id
FORMAT JSONEachRow`, table)
}

// StateNow runs the single "state now" query and applies machine-liveness rules.
func (s *ClickHouseStore) StateNow(ctx context.Context, now time.Time, staleAfter time.Duration) ([]Row, error) {
	if s.usingFiles(ctx) {
		return s.stateNowFiles(ctx, now, staleAfter)
	}
	out, err := s.DB.Query(ctx, StateNowQuery(s.table()), nil, nil)
	if err != nil {
		return nil, err
	}
	raw, err := parseJSONEachRow(out)
	if err != nil {
		return nil, err
	}
	return ResolveNow(raw, now, staleAfter), nil
}

func (s *ClickHouseStore) stateNowFiles(ctx context.Context, now time.Time, staleAfter time.Duration) ([]Row, error) {
	q := `SELECT
	argMax(body, splitByChar('/', path)[3]) AS body,
	argMax(updated, splitByChar('/', path)[3]) AS recorded_at
FROM ailog.files
WHERE startsWith(path, {p:String})
GROUP BY splitByChar('/', path)[2]
FORMAT JSONEachRow`
	out, err := s.DB.Query(ctx, q, map[string]string{"p": stateFilesPrefix}, nil)
	if err != nil {
		return nil, err
	}
	raw, err := parseFilesRows(out)
	if err != nil {
		return nil, err
	}
	return ResolveNow(raw, now, staleAfter), nil
}

// Since returns deduplicated state transition rows recorded after the given
// ClickHouse server timestamp, ordered by (recorded_at, agent_id, seq).
func (s *ClickHouseStore) Since(ctx context.Context, after time.Time, limit int) ([]Row, error) {
	if limit <= 0 || limit > 5000 {
		limit = 500
	}
	if s.usingFiles(ctx) {
		return s.sinceFiles(ctx, after, limit)
	}
	q := fmt.Sprintf(`SELECT
	agent_id,
	any(machine) AS machine,
	any(session_id) AS session_id,
	any(agent_name) AS agent_name,
	any(app) AS app,
	any(state) AS state,
	any(step) AS step,
	any(step_started_at) AS step_started_at,
	any(question_id) AS question_id,
	any(question) AS question,
	any(reason) AS reason,
	any(trace_id) AS trace_id,
	any(at) AS at,
	seq,
	min(recorded_at) AS recorded_at
FROM %s
WHERE recorded_at > parseDateTime64BestEffort({after:String}, 3, 'UTC')
GROUP BY agent_id, seq
ORDER BY recorded_at ASC, agent_id ASC, seq ASC
LIMIT %d
FORMAT JSONEachRow`, s.table(), limit)
	out, err := s.DB.Query(ctx, q, map[string]string{"after": formatCHTime(after)}, nil)
	if err != nil {
		return nil, err
	}
	return parseJSONEachRow(out)
}

func (s *ClickHouseStore) sinceFiles(ctx context.Context, after time.Time, limit int) ([]Row, error) {
	q := fmt.Sprintf(`SELECT
	any(body) AS body,
	min(updated) AS recorded_at
FROM ailog.files
WHERE startsWith(path, {p:String})
  AND updated > parseDateTime64BestEffort({after:String}, 3, 'UTC')
GROUP BY path
ORDER BY recorded_at ASC, path ASC
LIMIT %d
FORMAT JSONEachRow`, limit)
	out, err := s.DB.Query(ctx, q, map[string]string{"p": stateFilesPrefix, "after": formatCHTime(after)}, nil)
	if err != nil {
		return nil, err
	}
	return parseFilesRows(out)
}

func parseFilesRows(data []byte) ([]Row, error) {
	var rows []Row
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var env struct {
			Body       string `json:"body"`
			RecordedAt string `json:"recorded_at"`
		}
		if err := json.Unmarshal(line, &env); err != nil {
			return nil, fmt.Errorf("parse state file row: %w", err)
		}
		var r Row
		if err := json.Unmarshal([]byte(env.Body), &r); err != nil {
			continue
		}
		if ts := parseCHTime(env.RecordedAt); !ts.IsZero() {
			r.RecordedAt = ts
		}
		rows = append(rows, r)
	}
	return rows, sc.Err()
}

func parseJSONEachRow(data []byte) ([]Row, error) {
	var rows []Row
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 4<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var w wireRow
		if err := json.Unmarshal(line, &w); err != nil {
			return nil, fmt.Errorf("parse state row: %w", err)
		}
		rows = append(rows, fromWire(w))
	}
	return rows, sc.Err()
}
