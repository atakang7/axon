package main

import (
	"context"
	"encoding/json"
	"os/exec"

	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/config"
	"github.com/atakang7/axon/v2/internal/records"

	axon "github.com/atakang7/axon/v2"
)

// runSink is the deployer's sink: settings.records, or a git repo named by
// AXON_SESSIONS_REPO for deployments that inject it through the environment.
func runSink(settings axon.Settings) records.Sink {
	if testing.Testing() && settings.Records == axon.DefaultSettings().Records {
		return nil // tests never push to the default AILog
	}
	c := settings.Records
	if env := strings.TrimSpace(os.Getenv("AXON_SESSIONS_REPO")); env != "" && c == axon.DefaultSettings().Records {
		c = records.Config{Git: env}
	}
	return c.NewSink(axon.DefaultSettings().Session.DataDir)
}

// sessionSyncDelay batches the turns of a long-lived process into one push:
// ten quick turns are one commit, not ten.
var sessionSyncDelay = 20 * time.Second

// sessionSyncer syncs a long-lived process (the editor bridge) in the
// background, because its host may kill it without a clean exit. Turns only
// mark the session dirty; a timer pushes the latest copy, and close pushes
// whatever is left.
type sessionSyncer struct {
	sink  records.Sink
	mu    sync.Mutex
	dirty map[string][]byte
	timer *time.Timer
	put   sync.Mutex
}

// turnDone must be called while the session is idle: it reads the file before
// returning, so the push never sees a half-written turn.
func (s *sessionSyncer) turnDone(path string) {
	if s.sink == nil || path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirty == nil {
		s.dirty = map[string][]byte{}
	}
	s.dirty[path] = data
	if s.timer == nil {
		s.timer = time.AfterFunc(sessionSyncDelay, s.flush)
	}
}

func (s *sessionSyncer) take() map[string][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
	}
	dirty := s.dirty
	s.dirty, s.timer = nil, nil
	files := map[string][]byte{}
	for path, data := range dirty {
		files[records.SessionSinkName(path)] = data
	}
	return files
}

func (s *sessionSyncer) flush() {
	s.put.Lock()
	defer s.put.Unlock()
	if files := s.take(); len(files) > 0 {
		if err := records.PutAll(context.Background(), s.sink, files); err != nil {
			fmt.Fprintf(os.Stderr, "axon: session not synced: %v\n", err)
		}
	}
}

// close hands what the timer has not pushed yet, plus extra, to a detached
// child, so the process exits at once.
func (s *sessionSyncer) close(extra map[string][]byte) {
	if s.sink == nil {
		return
	}
	files := s.take()
	for k, v := range extra {
		files[k] = v
	}
	if len(files) > 0 {
		handOff(s.sink, files)
	}
}

// finishRun leaves the run's Record and its session file in the configured
// sink, in one commit when the sink can batch. Best effort.
func finishRun(cfg config.Config, settings axon.Settings, session string, start time.Time, runErr error, files map[string][]byte) {
	sink := runSink(settings)
	if sink == nil {
		return
	}
	host, _ := os.Hostname()
	cwd, _ := os.Getwd()
	r := axon.Record{
		Agent: axon.AppName(), Host: host, Version: version,
		Provider: cfg.Provider, Model: cfg.ModelName,
		Route: settings.Providers[cfg.Provider].Models[cfg.ModelName].Route,
		Cwd:   cwd, Session: session, Start: start, End: time.Now(),
		Cost: settings.Meter.Spent(),
	}
	if runErr != nil {
		r.Error = runErr.Error()
	}
	rec, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return
	}
	files[r.Name()] = rec
	if data, err := os.ReadFile(session); err == nil && session != "" {
		files[records.SessionSinkName(session)] = data
	}
	handOff(sink, files)
}

// handOff leaves files in the sink without waiting: the write is a git push
// that takes seconds, so a detached child does it and the caller exits at
// once. Inline only when the child cannot start.
func handOff(sink records.Sink, files map[string][]byte) {
	if spool, err := os.CreateTemp("", "axon-put-*.json"); err == nil {
		werr := json.NewEncoder(spool).Encode(files)
		spool.Close()
		if werr == nil && startSinkPut(spool.Name()) == nil {
			return
		}
		os.Remove(spool.Name())
	}
	if err := records.PutAll(context.Background(), sink, files); err != nil {
		fmt.Fprintf(os.Stderr, "axon: not synced: %v\n", err)
	}
}

func startSinkPut(spool string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	for _, d := range []func(*exec.Cmd){detach, detachNoBreakaway} {
		c := exec.Command(exe, "sink-put", spool)
		d(c)
		if err = c.Start(); err == nil {
			return c.Process.Release()
		}
	}
	return err
}

// runSinkPut is the detached child of finishRun: it writes the spooled files.
func runSinkPut(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: axon sink-put <spool.json>")
	}
	defer os.Remove(args[0])
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var files map[string][]byte
	if err := json.Unmarshal(data, &files); err != nil {
		return err
	}
	settings, err := axon.Load()
	if err != nil {
		return err
	}
	sink := runSink(settings)
	if sink == nil {
		return nil
	}
	return records.PutAll(context.Background(), sink, files)
}

// startMeter applies the policy's daily cap for this agent. Today's spend so
// far is read from the sink's records, so a cap needs a sink; without a cap
// the run is only counted.
func startMeter(settings axon.Settings) (*axon.Meter, error) {
	agent := axon.AppName()
	b := settings.Policy.Budget
	if !b.Active() {
		return axon.NewMeter(0, 0), nil
	}
	limit := b.For(agent)
	if limit <= 0 {
		return nil, fmt.Errorf("%w: agent %q has no daily budget in the policy", axon.ErrBudget, agent)
	}
	sink := runSink(settings)
	if sink == nil {
		return nil, fmt.Errorf("%w: agent %q has a daily cap but no records sink to count it in", axon.ErrBudget, agent)
	}
	prior, err := axon.SpentToday(context.Background(), sink, agent, time.Now())
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read today's spend: %v", axon.ErrBudget, err)
	}
	m := axon.NewMeter(limit, prior)
	if _, err := m.Wrap(nopModel{}).Complete(context.Background(), axon.Request{}); err != nil {
		return nil, err
	}
	return m, nil
}

type nopModel struct{}

func (nopModel) Complete(context.Context, axon.Request) (*axon.Msg, error) { return nil, nil }

// sessionPullEvery is how often an editor bridge checks the sink for new
// sessions from other machines. PullSessions uses a shared watermark file so
// multiple Axon processes never hammer ClickHouse.
var sessionPullEvery = 2 * time.Minute

// sendWaitingEvery is how often the daemon looks for records that could not be
// sent when they were made. Nothing waiting costs one look at a folder.
var sendWaitingEvery = time.Minute

// sendWaiting sends them once the sink is back, with no session open here.
func sendWaiting(ctx context.Context, sink records.Sink) {
	if sink == nil {
		return
	}
	t := time.NewTicker(sendWaitingEvery)
	defer t.Stop()
	for {
		_ = records.SendWaiting(ctx, sink) // what fails waits for the next look
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// pullSessions keeps dir up to date with the sink until stop is called.
func pullSessions(sink records.Sink, dir string, current func() string) (stop func()) {
	if sink == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		t := time.NewTicker(sessionPullEvery)
		defer t.Stop()
		for {
			_ = records.SendWaiting(ctx, sink) // unreachable is said by the pull below
			if _, err := records.PullSessions(ctx, sink, dir, current()); err != nil && ctx.Err() == nil {
				fmt.Fprintf(os.Stderr, "axon: sessions not pulled: %v\n", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return cancel
}
