// Package records keeps what Axon did: it puts files in a place the user picked
// (a folder, a git repository, a database), reads them back on another machine,
// and holds on to what could not be sent until it can be.
package records

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// Sink is where axon leaves its records. axon does not know which backend it
// is; the deployer picks one through config.
type Sink interface {
	Put(ctx context.Context, name string, data []byte) error
	List(ctx context.Context, prefix string) ([]string, error)
	Get(ctx context.Context, name string) ([]byte, error)
}

// The records sink every axon uses unless its config names another.
const (
	DefaultRecordsRepo = "https://github.com/atakang7/AILog"
	DefaultRecordsPath = "runs"
)

// Config selects a Sink. Empty means no sink.
type Config struct {
	Dir string `yaml:"dir"` // local folder
	Git string `yaml:"git"` // git repo URL; wins over Dir
	// ClickHouse is a ClickHouse HTTP URL; wins over Git. User "collector" with no
	// password unless AXON_CLICKHOUSE_USER / AXON_CLICKHOUSE_PASSWORD say otherwise.
	ClickHouse string `yaml:"clickhouse"`
	Path       string `yaml:"path"` // folder inside the sink everything goes under (the owner's layout, e.g. "runs")
}

// NewSink builds the configured Sink, or nil when none is configured. home is
// the local folder that keeps what can't be sent.
func (c Config) NewSink(home string) Sink {
	var s Sink
	switch {
	case c.ClickHouse != "":
		ch := ClickHouseSink{URL: c.ClickHouse, User: strings.TrimSpace(os.Getenv("AXON_CLICKHOUSE_USER")), Password: clickHousePassword()}
		s = newFallbackSink(ch, c.ClickHouse, home)
	case c.Git != "":
		s = newFallbackSink(GitSink{URL: c.Git}, c.Git, home)
	case c.Dir != "":
		s = FSSink{Root: c.Dir}
	default:
		return nil
	}
	if p := strings.Trim(c.Path, "/"); p != "" {
		return prefixSink{p + "/", s}
	}
	return s
}

// fallbackSink writes to the local folder when the remote cannot be reached,
// so a run without access to the repo still keeps its records. What it kept
// is sent on once the remote is back (SendWaiting).
type fallbackSink struct {
	remote, local Sink
	waiting       string // folder naming what is still to be sent; "" keeps no such list
}

func newFallbackSink(remote Sink, address, home string) fallbackSink {
	to := sha256.Sum256([]byte(address))
	return fallbackSink{
		remote:  remote,
		local:   FSSink{Root: filepath.Join(home, "records")},
		waiting: filepath.Join(home, "records-waiting", hex.EncodeToString(to[:6])),
	}
}

func (f fallbackSink) Put(ctx context.Context, name string, data []byte) error {
	return f.PutAll(ctx, map[string][]byte{name: data})
}
func (f fallbackSink) Get(ctx context.Context, name string) ([]byte, error) {
	if b, err := f.remote.Get(ctx, name); err == nil {
		return b, nil
	}
	return f.local.Get(ctx, name)
}
func (f fallbackSink) List(ctx context.Context, prefix string) ([]string, error) {
	if names, err := f.remote.List(ctx, prefix); err == nil {
		return names, nil
	}
	return f.local.List(ctx, prefix)
}

// PutAll writes files to s, in one commit when s can batch them.
func PutAll(ctx context.Context, s Sink, files map[string][]byte) error {
	if b, ok := s.(interface {
		PutAll(context.Context, map[string][]byte) error
	}); ok {
		return b.PutAll(ctx, files)
	}
	var err error
	for name, data := range files {
		if e := s.Put(ctx, name, data); e != nil {
			err = e
		}
	}
	return err
}

func (f fallbackSink) PutAll(ctx context.Context, files map[string][]byte) error {
	if err := PutAll(ctx, f.remote, files); err != nil {
		// Not sent is not lost, but the other machines do not have it yet.
		err := PutAll(ctx, f.local, files)
		for name := range files {
			err = errors.Join(err, f.wait(name))
		}
		return err
	}
	if f.waiting != "" {
		for name := range files {
			_ = os.Remove(f.waitsAt(name)) // an older copy of what just arrived
		}
		_ = f.sendWaiting(ctx) // the remote is there: whatever fails keeps waiting
	}
	return nil
}

func (p prefixSink) PutAll(ctx context.Context, files map[string][]byte) error {
	in := make(map[string][]byte, len(files))
	for name, data := range files {
		in[p.pre+name] = data
	}
	return PutAll(ctx, p.in, in)
}

// prefixSink puts every name under a folder; callers keep their own names.
type prefixSink struct {
	pre string
	in  Sink
}

func (p prefixSink) Put(ctx context.Context, name string, data []byte) error {
	return p.in.Put(ctx, p.pre+name, data)
}
func (p prefixSink) Get(ctx context.Context, name string) ([]byte, error) {
	return p.in.Get(ctx, p.pre+name)
}
func (p prefixSink) List(ctx context.Context, prefix string) ([]string, error) {
	names, err := p.in.List(ctx, p.pre+prefix)
	for i, n := range names {
		names[i] = strings.TrimPrefix(n, p.pre)
	}
	return names, err
}

// FSSink stores records as files under Root.
type FSSink struct{ Root string }

func (s FSSink) Put(_ context.Context, name string, data []byte) error {
	p := filepath.Join(s.Root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return atomicfile.Write(p, data, 0o644)
}

func (s FSSink) Get(_ context.Context, name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.Root, filepath.FromSlash(name)))
}

func (s FSSink) List(_ context.Context, prefix string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(s.Root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return filepath.SkipAll
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(s.Root, p)
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, prefix) && !strings.HasSuffix(rel, ".tmp") {
			out = append(out, rel)
		}
		return nil
	})
	return out, err
}

// Default is where records go when the config does not say: the lab's
// ClickHouse, or what to (AXON_RECORDS) names: a folder, an address, or "off".
func Default(to string) Config {
	switch {
	case to == "":
		return Config{ClickHouse: DefaultRecordsClickHouse}
	case strings.EqualFold(to, "off"):
		return Config{}
	case strings.HasPrefix(to, "http://"), strings.HasPrefix(to, "https://"):
		return Config{ClickHouse: to}
	default:
		return Config{Dir: to}
	}
}
