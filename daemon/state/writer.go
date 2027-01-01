package state

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/proctree"
)

// WriterOptions configures a daemon-owned state Writer.
type WriterOptions struct {
	Machine           string
	StateDir          string
	Store             *ClickHouseStore // optional; nil keeps local queue/memory only
	Redact            func(string) string
	PIDAlive          func(int) bool
	FlushDelay        time.Duration // default 500ms (max 1s batching)
	WatchInterval     time.Duration // default 5s dead-agent scan
	HeartbeatInterval time.Duration // default 10s daemon heartbeat
	RetryDelay        time.Duration // default 2s retry when DB is away
}

// Writer is owned by the daemon: it assigns monotonic per-agent sequence
// numbers, persists rows to a local durable queue file, flushes batches to
// ClickHouse within 1s, detects dead agent processes, and emits daemon
// heartbeats. Record never blocks on the network.
type Writer struct {
	machine   string
	dir       string
	queuePath string
	sentPath  string
	seqPath   string
	store     *ClickHouseStore
	redact    func(string) string
	pidAlive  func(int) bool

	flushDelay time.Duration
	watchEvery time.Duration
	hbEvery    time.Duration
	retryDelay time.Duration

	flushMu sync.Mutex
	mu      sync.Mutex
	seqs    map[string]uint64
	pids    map[string]int
	last    map[string]Row
	history []Row // recent in-memory ring for local fallback / live subscribers
	subs    map[chan Row]struct{}
	closed  bool
	ensured bool

	flushCh chan struct{}
	stopCh  chan struct{}
	doneCh  chan struct{}
}

// NewWriter starts a daemon state writer. Call Close on daemon shutdown.
func NewWriter(opts WriterOptions) *Writer {
	if opts.Machine == "" {
		opts.Machine = "local"
	}
	if opts.PIDAlive == nil {
		opts.PIDAlive = proctree.PIDAlive
	}
	if opts.FlushDelay <= 0 {
		opts.FlushDelay = 500 * time.Millisecond
	}
	if opts.FlushDelay > time.Second {
		opts.FlushDelay = time.Second
	}
	if opts.WatchInterval <= 0 {
		opts.WatchInterval = 5 * time.Second
	}
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = 10 * time.Second
	}
	if opts.RetryDelay <= 0 {
		opts.RetryDelay = 2 * time.Second
	}

	w := &Writer{
		machine:    opts.Machine,
		dir:        opts.StateDir,
		store:      opts.Store,
		redact:     opts.Redact,
		pidAlive:   opts.PIDAlive,
		flushDelay: opts.FlushDelay,
		watchEvery: opts.WatchInterval,
		hbEvery:    opts.HeartbeatInterval,
		retryDelay: opts.RetryDelay,
		seqs:       map[string]uint64{},
		pids:       map[string]int{},
		last:       map[string]Row{},
		subs:       map[chan Row]struct{}{},
		flushCh:    make(chan struct{}, 1),
		stopCh:     make(chan struct{}),
		doneCh:     make(chan struct{}),
	}
	if w.dir != "" {
		_ = os.MkdirAll(w.dir, 0o700)
		w.queuePath = filepath.Join(w.dir, "agent-state-queue.jsonl")
		w.sentPath = filepath.Join(w.dir, "agent-state-queue.sent")
		w.seqPath = filepath.Join(w.dir, "agent-state-seq.json")
		w.loadSeqs()
	}

	// Emit initial daemon heartbeat immediately so readers know this machine is live.
	w.recordHeartbeat(Idle)
	go w.loop()
	return w
}

// Record appends a state change for an agent. pid > 0 enables dead-process
// detection for that agent. Record never blocks on ClickHouse.
func (w *Writer) Record(r Row, pid int) Row {
	if r.AgentID == "" {
		return r
	}
	if r.Machine == "" {
		r.Machine = w.machine
	}
	if !Valid(r.State) {
		r.State = Unknown
	}
	if r.At.IsZero() {
		r.At = time.Now().UTC()
	} else {
		r.At = r.At.UTC()
	}
	r = Scrub(r, w.redact)

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return r
	}
	w.seqs[r.AgentID]++
	r.Seq = w.seqs[r.AgentID]
	r.RecordedAt = time.Now().UTC()
	w.last[r.AgentID] = r
	if pid > 0 && IsActive(r.State) {
		w.pids[r.AgentID] = pid
	} else if !IsActive(r.State) {
		delete(w.pids, r.AgentID)
	}
	w.history = append(w.history, r)
	if len(w.history) > 2000 {
		w.history = append([]Row(nil), w.history[len(w.history)-1000:]...)
	}
	w.appendQueueLocked(r)
	w.saveSeqsLocked()
	subs := make([]chan Row, 0, len(w.subs))
	for ch := range w.subs {
		subs = append(subs, ch)
	}
	w.mu.Unlock()

	for _, ch := range subs {
		select {
		case ch <- r:
		default:
		}
	}
	w.triggerFlush()
	return r
}

// Subscribe returns a live channel of newly recorded rows and an unsubscribe func.
func (w *Writer) Subscribe() (<-chan Row, func()) {
	ch := make(chan Row, 128)
	w.mu.Lock()
	w.subs[ch] = struct{}{}
	w.mu.Unlock()
	return ch, func() {
		w.mu.Lock()
		delete(w.subs, ch)
		w.mu.Unlock()
	}
}

// LocalStateNow returns the current resolved state from this daemon's local view.
func (w *Writer) LocalStateNow(now time.Time, staleAfter time.Duration) []Row {
	w.mu.Lock()
	rows := make([]Row, 0, len(w.last))
	for _, r := range w.last {
		rows = append(rows, r)
	}
	w.mu.Unlock()
	return ResolveNow(rows, now, staleAfter)
}

// LocalSince returns recent local rows recorded after the given time.
func (w *Writer) LocalSince(after time.Time) []Row {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []Row
	for _, r := range w.history {
		if r.RecordedAt.After(after) {
			out = append(out, r)
		}
	}
	return out
}

// FlushNow synchronously flushes any pending queued rows to ClickHouse.
func (w *Writer) FlushNow(ctx context.Context) error {
	return w.flush(ctx)
}

// Close emits a final daemon done heartbeat, stops background loops, and
// attempts one quick flush.
func (w *Writer) Close() error {
	w.recordHeartbeat(Done)
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	w.closed = true
	close(w.stopCh)
	w.mu.Unlock()

	<-w.doneCh
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return w.flush(ctx)
}

func (w *Writer) recordHeartbeat(st State) {
	w.Record(Row{
		AgentID:   DaemonAgentID(w.machine),
		Machine:   w.machine,
		AgentName: AppDaemon,
		App:       AppDaemon,
		State:     st,
		At:        time.Now().UTC(),
	}, 0)
}

func (w *Writer) triggerFlush() {
	select {
	case w.flushCh <- struct{}{}:
	default:
	}
}

func (w *Writer) loop() {
	defer close(w.doneCh)
	watchTick := time.NewTicker(w.watchEvery)
	defer watchTick.Stop()
	hbTick := time.NewTicker(w.hbEvery)
	defer hbTick.Stop()

	var flushTimer *time.Timer
	var flushC <-chan time.Time
	armFlush := func(d time.Duration) {
		if flushTimer == nil {
			flushTimer = time.NewTimer(d)
			flushC = flushTimer.C
		}
	}
	// If there are leftover queued rows from a previous run, flush them soon.
	if w.hasQueued() {
		armFlush(w.flushDelay)
	}

	for {
		select {
		case <-w.stopCh:
			if flushTimer != nil {
				flushTimer.Stop()
			}
			return
		case <-w.flushCh:
			armFlush(w.flushDelay)
		case <-flushC:
			flushTimer = nil
			flushC = nil
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := w.flush(ctx)
			cancel()
			if err != nil {
				armFlush(w.retryDelay)
			}
		case <-watchTick.C:
			w.checkDeadAgents()
		case <-hbTick.C:
			w.recordHeartbeat(Idle)
		}
	}
}

// checkDeadAgents inspects tracked PIDs and records unknown for any process
// that exited without reporting done or failed.
func (w *Writer) checkDeadAgents() {
	w.mu.Lock()
	var dead []Row
	for id, pid := range w.pids {
		if pid <= 0 {
			continue
		}
		if !w.pidAlive(pid) {
			if prev, ok := w.last[id]; ok && IsActive(prev.State) {
				dead = append(dead, prev)
			}
		}
	}
	w.mu.Unlock()

	for _, prev := range dead {
		w.Record(Row{
			AgentID:   prev.AgentID,
			Machine:   prev.Machine,
			SessionID: prev.SessionID,
			AgentName: prev.AgentName,
			App:       prev.App,
			State:     Unknown,
			Reason:    "process exited without reporting",
			TraceID:   prev.TraceID,
			At:        time.Now().UTC(),
		}, 0)
	}
}

func (w *Writer) loadSeqs() {
	if w.seqPath == "" {
		return
	}
	b, err := atomicfile.Read(w.seqPath)
	if err != nil {
		return
	}
	_ = json.Unmarshal(b, &w.seqs)
}

func (w *Writer) saveSeqsLocked() {
	if w.seqPath == "" {
		return
	}
	b, err := json.Marshal(w.seqs)
	if err == nil {
		_ = atomicfile.Write(w.seqPath, b, 0o600)
	}
}

func (w *Writer) appendQueueLocked(r Row) {
	if w.queuePath == "" {
		return
	}
	line, err := json.Marshal(r)
	if err != nil {
		return
	}
	line = append(line, '\n')
	f, err := os.OpenFile(w.queuePath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	_, _ = f.Write(line)
	_ = f.Close()
}

func (w *Writer) sentOffset() int64 {
	if w.sentPath == "" {
		return 0
	}
	b, err := os.ReadFile(w.sentPath)
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return n
}

func (w *Writer) saveSentOffset(n int64) error {
	if w.sentPath == "" {
		return nil
	}
	return atomicfile.Write(w.sentPath, []byte(strconv.FormatInt(n, 10)), 0o600)
}

func (w *Writer) hasQueued() bool {
	if w.queuePath == "" {
		return false
	}
	st, err := os.Stat(w.queuePath)
	return err == nil && st.Size() > w.sentOffset()
}

func (w *Writer) flush(ctx context.Context) error {
	if w.store == nil || w.queuePath == "" {
		return nil
	}
	w.flushMu.Lock()
	defer w.flushMu.Unlock()

	if !w.ensured {
		if err := w.store.EnsureTable(ctx); err != nil {
			// If CREATE TABLE is denied, log once and fall back cleanly.
			log.Printf("axon state: ensure table: %v", err)
		}
		w.ensured = true
	}

	sent := w.sentOffset()
	f, err := os.Open(w.queuePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := f.Seek(sent, io.SeekStart); err != nil {
		_ = f.Close()
		return err
	}

	var batch []Row
	var consumed int64
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			consumed += int64(len(line))
			var row Row
			if json.Unmarshal(bytes.TrimSpace(line), &row) == nil && row.AgentID != "" {
				batch = append(batch, row)
			}
		}
		if err != nil {
			break
		}
	}
	_ = f.Close()

	if len(batch) == 0 {
		return nil
	}
	if err := w.store.Insert(ctx, batch); err != nil {
		return err
	}
	newSent := sent + consumed
	if err := w.saveSentOffset(newSent); err != nil {
		return err
	}
	// Compact the queue file once fully drained so it stays tiny on disk.
	w.mu.Lock()
	if st, err := os.Stat(w.queuePath); err == nil && st.Size() == newSent {
		_ = os.Truncate(w.queuePath, 0)
		_ = w.saveSentOffset(0)
	}
	w.mu.Unlock()
	return nil
}
