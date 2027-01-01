package roster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// ErrAgentNotFound is returned when a target agent cannot be resolved.
var ErrAgentNotFound = errors.New("roster: agent not found")

// ---------------------------------------------------------------------------
// Local Filesystem Inbox Store
// ---------------------------------------------------------------------------

// LocalStore discovers and communicates with Axon agents running on this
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
func (s *LocalStore) List(_ context.Context) ([]home.Card, error) {
	files, _ := filepath.Glob(filepath.Join(s.AgentsDir(), "*.json"))
	var out []home.Card
	for _, f := range files {
		if strings.HasSuffix(f, ".in.json") || strings.HasSuffix(f, ".reply.json") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var card home.Card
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

// Send writes a VoiceCommand to a local agent's inbox file.
func (s *LocalStore) Send(ctx context.Context, card home.Card, cmd VoiceCommand) (string, error) {
	if card.PID <= 0 {
		return "", fmt.Errorf("%w: local card %q has no PID", ErrAgentNotFound, card.ID)
	}
	if cmd.Type == "" {
		cmd.Type = CmdDispatch
	}
	data, err := json.Marshal(cmd)
	if err != nil {
		return "", err
	}
	// The agent reads its inbox in Dir itself; AgentsDir holds only cards.
	inPath := filepath.Join(s.Dir, strconv.Itoa(card.PID)+".in.json")
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if err := atomicfile.Offer(ctx, inPath, data, 0o600); err != nil {
		return "", err
	}
	return cmd.Reply, nil
}

// Resolve finds an home.Card by exact ID, PID string, or case-insensitive name/project.
func Resolve(cards []home.Card, target string) (home.Card, bool) {
	t := strings.TrimSpace(strings.ToLower(target))
	if t == "" {
		return home.Card{}, false
	}
	for _, c := range cards {
		if strings.ToLower(c.ID) == t || (c.PID > 0 && strconv.Itoa(c.PID) == t) {
			return c, true
		}
	}
	for _, c := range cards {
		if strings.ToLower(c.Name) == t || strings.ToLower(c.Project) == t {
			return c, true
		}
	}
	for _, c := range cards {
		if strings.Contains(strings.ToLower(c.Name), t) || strings.Contains(strings.ToLower(c.Topic), t) {
			return c, true
		}
	}
	return home.Card{}, false
}
