package axon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
)

// Sink is where axon leaves its records. axon does not know which backend it
// is; the deployer picks one through config.
type Sink interface {
	Put(ctx context.Context, name string, data []byte) error
	List(ctx context.Context, prefix string) ([]string, error)
	Get(ctx context.Context, name string) ([]byte, error)
}

// SinkConfig selects a Sink. Empty means no sink.
type SinkConfig struct {
	Dir string `yaml:"dir"` // local folder
	Git string `yaml:"git"` // git repo URL; wins over Dir
}

// NewSink builds the configured Sink, or nil when none is configured.
func (c SinkConfig) NewSink() Sink {
	switch {
	case c.Git != "":
		return GitSink{URL: c.Git}
	case c.Dir != "":
		return FSSink{Root: c.Dir}
	}
	return nil
}

// FSSink stores records as files under Root.
type FSSink struct{ Root string }

func (s FSSink) Put(_ context.Context, name string, data []byte) error {
	p := filepath.Join(s.Root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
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
