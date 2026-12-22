package roster

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// LocalStore discovers the Axon agents running on this
// machine via atomic JSON files under Dir/agents/.
type LocalStore struct {
	Dir      string
	Machine  string
	PIDAlive func(int) bool
}

// AgentsDir returns the directory holding the cards of local agents.
func (s *LocalStore) AgentsDir() string {
	return filepath.Join(s.Dir, "agents")
}

// WriteAtomic is atomicfile.Write, making the folder first.
func WriteAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(path, data, 0o600)
}

func (s *LocalStore) machineName() string {
	if s.Machine != "" {
		return s.Machine
	}
	h, _ := os.Hostname()
	if h == "" {
		return "local"
	}
	return h
}

// List returns all live local AgentCards, reaping dead PID files.
func (s *LocalStore) List(_ context.Context) ([]AgentCard, error) {
	files, _ := filepath.Glob(filepath.Join(s.AgentsDir(), "*.json"))
	var out []AgentCard
	for _, f := range files {
		if strings.HasSuffix(f, ".in.json") || strings.HasSuffix(f, ".reply.json") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var card AgentCard
		if json.Unmarshal(data, &card) != nil {
			continue
		}
		if card.PID > 0 && s.PIDAlive != nil && !s.PIDAlive(card.PID) {
			_ = os.Remove(f)
			continue
		}
		if card.Machine == "" {
			card.Machine = s.machineName()
		}
		if card.ID == "" && card.PID > 0 {
			card.ID = fmt.Sprintf("%s:%d", card.Machine, card.PID)
		}
		if card.Project == "" && card.Cwd != "" {
			card.Project = filepath.Base(card.Cwd)
		}
		if card.Name == "" {
			card.Name = card.Project
		}
		if card.State == "" {
			if card.Busy {
				card.State = "working"
			} else {
				card.State = "idle"
			}
		}
		out = append(out, card)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}
