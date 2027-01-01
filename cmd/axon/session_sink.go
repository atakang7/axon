package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coding/config"
	"github.com/atakang7/axon/v2/internal/proctree"
	"github.com/atakang7/axon/v2/internal/records"
	"github.com/atakang7/axon/v2/plug/clickhouse"
	axon "github.com/atakang7/axon/v2/runtime"
)

// runSink is the deployer's sink: settings.records, or a git repo named by
// AXON_SESSIONS_REPO for deployments that inject it through the environment.
func runSink(settings axon.Settings) axon.Sink {
	if testing.Testing() && settings.Records == axon.DefaultSettings().Records {
		return nil // tests never push to the default AILog
	}
	return withRecords(settings).Records.NewSink()
}

func withRecords(settings axon.Settings) axon.Settings {
	if env := strings.TrimSpace(os.Getenv("AXON_SESSIONS_REPO")); env != "" && settings.Records == axon.DefaultSettings().Records {
		settings.Records = axon.SinkConfig{Git: env}
	}
	return settings
}

func init() { clickhouse.Later = startSessionsPut }

// startSessionsPut copies the sessions in dir that the database lacks from a
// detached child, so a closing agent never waits for the network.
func startSessionsPut(dir string) error { return startDetached("sessions-put", dir) }

func runSessionsPut(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: axon sessions-put <folder>")
	}
	settings, err := axon.Load()
	if err != nil {
		return err
	}
	return clickhouse.Copy(withRecords(settings), args[0])
}

// closeRun ends an agent's run: its tools stop, the session is released, and
// the record is left in the sink. stopLive is nil when the session was never
// locked.
func closeRun(l launch, agent *axon.Agent, stopLive func(map[string][]byte), start time.Time, runErr error) {
	agent.Close()
	final := map[string][]byte{}
	if stopLive != nil {
		stopLive(final)
	}
	finishRun(l.cfg, l.settings, agent.SessionPath(), start, runErr, final)
}

// finishRun leaves the run's Record in the configured sink, in one commit when the sink can batch. Best effort.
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
	// ClickHouse gets sessions from their own bridge; other sinks get the file.
	if _, ok := records.FindClickHouse(sink); !ok && session != "" {
		if data, err := os.ReadFile(session); err == nil {
			files[records.SessionSinkName(session)] = data
		}
	}
	handOff(sink, files)
}

// handOff leaves files in the sink without waiting: the write is a git push
// that takes seconds, so a detached child does it and the caller exits at
// once. Inline only when the child cannot start.
func handOff(sink axon.Sink, files map[string][]byte) {
	if spool, err := os.CreateTemp("", "axon-put-*.json"); err == nil {
		werr := json.NewEncoder(spool).Encode(files)
		spool.Close()
		if werr == nil && startDetached("sink-put", spool.Name()) == nil {
			return
		}
		os.Remove(spool.Name())
	}
	if err := axon.PutAll(context.Background(), sink, files); err != nil {
		fmt.Fprintf(os.Stderr, "axon: not synced: %v\n", err)
	}
}

// outlives hears the process number of what goes on when this program ends.
var outlives = func(pid int) {}

func startDetached(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	for _, d := range []func(*exec.Cmd){proctree.Detach, proctree.DetachNoBreakaway} {
		c := exec.Command(exe, args...)
		d(c)
		if err = c.Start(); err == nil {
			outlives(c.Process.Pid)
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
