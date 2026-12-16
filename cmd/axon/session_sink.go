package main

import (
	"context"
	"encoding/json"
	"os/exec"

	"fmt"
	"github.com/atakang7/axon/v2/internal/config"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	axon "github.com/atakang7/axon/v2"
)

// runSink is the deployer's sink: settings.records, or a git repo named by
// AXON_SESSIONS_REPO for deployments that inject it through the environment.
func runSink(settings axon.Settings) axon.Sink {
	if testing.Testing() && settings.Records == axon.DefaultSettings().Records {
		return nil // tests never push to the default AILog
	}
	c := settings.Records
	if env := strings.TrimSpace(os.Getenv("AXON_SESSIONS_REPO")); env != "" && c == axon.DefaultSettings().Records {
		c = axon.SinkConfig{Git: env}
	}
	return c.NewSink()
}

func putSession(sink axon.Sink, path string, data []byte) {
	host, _ := os.Hostname()
	name := fmt.Sprintf("sessions/%s/%s/%s", axon.AppName(), host, filepath.Base(path))
	if err := sink.Put(context.Background(), name, data); err != nil {
		fmt.Fprintf(os.Stderr, "axon: session not synced: %v\n", err)
	}
}

// sessionSyncer syncs a long-lived process (the editor bridge) after each turn,
// in the background, because its host may kill it without a clean exit.
type sessionSyncer struct {
	sink   axon.Sink
	wg     sync.WaitGroup
	put    sync.Mutex
	mu     sync.Mutex
	latest map[string]int
}

// turnDone must be called while the session is idle: it reads the file before
// returning, then puts it. A put that is overtaken by a newer turn is skipped.
func (s *sessionSyncer) turnDone(path string) {
	if s.sink == nil || path == "" {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	s.mu.Lock()
	if s.latest == nil {
		s.latest = map[string]int{}
	}
	s.latest[path]++
	turn := s.latest[path]
	s.mu.Unlock()
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		s.put.Lock()
		defer s.put.Unlock()
		s.mu.Lock()
		stale := s.latest[path] != turn
		s.mu.Unlock()
		if !stale {
			putSession(s.sink, path, data)
		}
	}()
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
		files[fmt.Sprintf("sessions/%s/%s/%s", axon.AppName(), host, filepath.Base(session))] = data
	}
	// The write is a git push that takes seconds; a detached child does it,
	// so the run exits at once. Inline only when the child cannot start.
	if spool, err := os.CreateTemp("", "axon-put-*.json"); err == nil {
		werr := json.NewEncoder(spool).Encode(files)
		spool.Close()
		if werr == nil && startSinkPut(spool.Name()) == nil {
			return
		}
		os.Remove(spool.Name())
	}
	if err := axon.PutAll(context.Background(), sink, files); err != nil {
		fmt.Fprintf(os.Stderr, "axon: run not recorded: %v\n", err)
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
	return axon.PutAll(context.Background(), sink, files)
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
