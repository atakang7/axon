package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/netx"
	"github.com/atakang7/axon/v2/internal/node"
)

// ErrAgentNotFound is returned when a target agent cannot be resolved.
var ErrAgentNotFound = errors.New("voice: agent not found")

// AgentSource provides live AgentCards and command delivery for one backend
// (local filesystem inbox or remote Tailscale axon-node peers).
type AgentSource interface {
	List(ctx context.Context) ([]AgentCard, error)
	Send(ctx context.Context, card AgentCard, cmd VoiceCommand) (string, error)
	Spawn(ctx context.Context, req SpawnRequest) (AgentCard, error)
}

// ---------------------------------------------------------------------------
// Local Filesystem Inbox Store
// ---------------------------------------------------------------------------

// LocalStore discovers and communicates with Axon agents running on this
// machine via atomic JSON files under Dir/agents/.
type LocalStore struct {
	Dir      string
	Machine  string
	PIDAlive func(int) bool
	OnSpawn  func(ctx context.Context, req SpawnRequest) (AgentCard, error)
}

// AgentsDir returns the directory holding local agent presence & inbox files.
func (s *LocalStore) AgentsDir() string {
	return filepath.Join(s.Dir, "agents")
}

// WriteAtomic writes data to path via a temp file and rename.
func WriteAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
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

// Send writes a VoiceCommand to a local agent's inbox file.
func (s *LocalStore) Send(_ context.Context, card AgentCard, cmd VoiceCommand) (string, error) {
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
	inPath := filepath.Join(s.AgentsDir(), strconv.Itoa(card.PID)+".in.json")
	if err := WriteAtomic(inPath, data); err != nil {
		return "", err
	}
	return cmd.Reply, nil
}

// Spawn starts a local agent using OnSpawn if configured.
func (s *LocalStore) Spawn(ctx context.Context, req SpawnRequest) (AgentCard, error) {
	if s.OnSpawn == nil {
		return AgentCard{}, errors.New("voice: local agent spawning not configured")
	}
	return s.OnSpawn(ctx, req)
}

// WatchInbox keeps this process's AgentCard published and delivers inbound
// VoiceCommands to out. Removes presence files on context cancellation.
func WatchInbox(ctx context.Context, dir string, cardFn func() AgentCard, out chan<- VoiceCommand) {
	agentsDir := filepath.Join(dir, "agents")
	_ = os.MkdirAll(agentsDir, 0o700)
	pid := os.Getpid()
	me := filepath.Join(agentsDir, strconv.Itoa(pid)+".json")
	in := filepath.Join(agentsDir, strconv.Itoa(pid)+".in.json")
	defer os.Remove(me)
	defer os.Remove(in)

	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	var last []byte
	for {
		c := cardFn()
		c.PID = pid
		if c.Machine == "" {
			c.Machine, _ = os.Hostname()
		}
		if c.ID == "" {
			c.ID = fmt.Sprintf("%s:%d", c.Machine, pid)
		}
		if c.Project == "" && c.Cwd != "" {
			c.Project = filepath.Base(c.Cwd)
		}
		if c.Name == "" {
			c.Name = c.Project
		}
		if c.State == "" {
			if c.Busy {
				c.State = "working"
			} else {
				c.State = "idle"
			}
		}
		c.UpdatedAt = time.Now()
		if data, err := json.Marshal(c); err == nil && !bytes.Equal(data, last) {
			if WriteAtomic(me, data) == nil {
				last = data
			}
		}

		// Interrupt/decide/stop commands are delivered immediately even while busy.
		if data, err := os.ReadFile(in); err == nil {
			var cmd VoiceCommand
			if json.Unmarshal(data, &cmd) == nil {
				urgent := cmd.Type == CmdInterrupt || cmd.Type == CmdStop || cmd.Type == CmdDecide || cmd.QueueMode == "interrupt"
				if urgent || !c.Busy {
					_ = os.Remove(in)
					if cmd.Type == "" {
						cmd.Type = CmdDispatch
					}
					select {
					case out <- cmd:
					case <-ctx.Done():
						return
					}
				}
			} else {
				_ = os.Remove(in)
			}
		}

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ---------------------------------------------------------------------------
// Remote Tailscale / axon-node Store
// ---------------------------------------------------------------------------

// RemoteStore discovers and manages Axon agents on remote machines running
// axon-node (over Tailscale or static peers).
type RemoteStore struct {
	Discovery node.Discovery
	Token     string
	HTTP      *http.Client

	mu       sync.RWMutex
	peerByID map[string]string // agentID -> host:port
	peerHost map[string]string // machine name -> host:port
}

func (r *RemoteStore) client() *http.Client {
	if r.HTTP != nil {
		return r.HTTP
	}
	return netx.NewClient(netx.Options{Timeout: 3 * time.Second})
}

func (r *RemoteStore) do(ctx context.Context, method, addr, path string, payload any) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+addr+path, body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.Token != "" {
		req.Header.Set("Authorization", "Bearer "+r.Token)
	}
	resp, err := r.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("remote node %s %s: %d %s", addr, path, resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// List polls every discovered axon-node peer's GET /agents endpoint in parallel.
func (r *RemoteStore) List(ctx context.Context) ([]AgentCard, error) {
	if r.Discovery == nil {
		return nil, nil
	}
	peers, err := r.Discovery.Peers(ctx)
	if err != nil || len(peers) == 0 {
		return nil, err
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		all  []AgentCard
		byID = map[string]string{}
		byM  = map[string]string{}
	)
	for _, addr := range peers {
		wg.Add(1)
		go func(addr string) {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			raw, err := r.do(pctx, http.MethodGet, addr, "/agents", nil)
			if err != nil {
				return
			}
			var cards []AgentCard
			if json.Unmarshal(raw, &cards) != nil {
				return
			}
			mu.Lock()
			for _, c := range cards {
				if c.ID != "" {
					byID[c.ID] = addr
				}
				if c.Machine != "" {
					byM[strings.ToLower(c.Machine)] = addr
				}
				all = append(all, c)
			}
			mu.Unlock()
		}(addr)
	}
	wg.Wait()

	r.mu.Lock()
	r.peerByID = byID
	r.peerHost = byM
	r.mu.Unlock()

	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	return all, nil
}

// Send delivers a VoiceCommand to a remote agent via POST /agents/{id}/cmd.
func (r *RemoteStore) Send(ctx context.Context, card AgentCard, cmd VoiceCommand) (string, error) {
	r.mu.RLock()
	addr := r.peerByID[card.ID]
	if addr == "" && card.Machine != "" {
		addr = r.peerHost[strings.ToLower(card.Machine)]
	}
	r.mu.RUnlock()
	if addr == "" {
		return "", fmt.Errorf("%w: no node address for %s", ErrAgentNotFound, card.ID)
	}
	raw, err := r.do(ctx, http.MethodPost, addr, "/agents/"+url.PathEscape(card.ID)+"/cmd", cmd)
	if err != nil {
		return "", err
	}
	var resp struct {
		Reply string `json:"reply"`
	}
	_ = json.Unmarshal(raw, &resp)
	return resp.Reply, nil
}

// Spawn requests a remote axon-node to start a new headless Axon worker.
func (r *RemoteStore) Spawn(ctx context.Context, req SpawnRequest) (AgentCard, error) {
	r.mu.RLock()
	addr := r.peerHost[strings.ToLower(req.Machine)]
	r.mu.RUnlock()
	if addr == "" {
		return AgentCard{}, fmt.Errorf("%w: unknown remote machine %q", ErrAgentNotFound, req.Machine)
	}
	raw, err := r.do(ctx, http.MethodPost, addr, "/agents/spawn", req)
	if err != nil {
		return AgentCard{}, err
	}
	var card AgentCard
	if err := json.Unmarshal(raw, &card); err != nil {
		return AgentCard{}, err
	}
	return card, nil
}

// ---------------------------------------------------------------------------
// Fleet Registry (Unified View + Sticky Focus)
// ---------------------------------------------------------------------------

// FleetRegistry merges local and remote AgentSources and tracks the active
// focused agent for natural multi-turn follow-ups.
type FleetRegistry struct {
	Local  *LocalStore
	Remote *RemoteStore

	mu          sync.RWMutex
	activeFocus string
	lastCards   []AgentCard
}

// Focus returns the currently pinned agent ID, if any.
func (f *FleetRegistry) Focus() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.activeFocus
}

// SetFocus pins an agent ID as the active conversation target.
func (f *FleetRegistry) SetFocus(agentID string) {
	f.mu.Lock()
	f.activeFocus = agentID
	f.mu.Unlock()
}

// Snapshot queries local and remote sources and returns the deduplicated fleet.
func (f *FleetRegistry) Snapshot(ctx context.Context) []AgentCard {
	seen := map[string]bool{}
	var out []AgentCard
	add := func(cards []AgentCard) {
		for _, c := range cards {
			if c.ID == "" || seen[c.ID] {
				continue
			}
			seen[c.ID] = true
			out = append(out, c)
		}
	}
	if f.Local != nil {
		if cards, err := f.Local.List(ctx); err == nil {
			add(cards)
		}
	}
	if f.Remote != nil {
		if cards, err := f.Remote.List(ctx); err == nil {
			add(cards)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	f.mu.Lock()
	f.lastCards = out
	f.mu.Unlock()
	return out
}

// Resolve finds an AgentCard by exact ID, PID string, or case-insensitive name/project.
func (f *FleetRegistry) Resolve(cards []AgentCard, target string) (AgentCard, bool) {
	t := strings.TrimSpace(strings.ToLower(target))
	if t == "" {
		return AgentCard{}, false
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
	return AgentCard{}, false
}

// Send delivers cmd to card via its owning source (local or remote).
func (f *FleetRegistry) Send(ctx context.Context, card AgentCard, cmd VoiceCommand) (string, error) {
	if f.Local != nil && card.Machine == f.Local.machineName() && card.PID > 0 {
		return f.Local.Send(ctx, card, cmd)
	}
	if f.Remote != nil {
		if reply, err := f.Remote.Send(ctx, card, cmd); err == nil {
			return reply, nil
		}
	}
	if f.Local != nil && card.PID > 0 {
		return f.Local.Send(ctx, card, cmd)
	}
	return "", fmt.Errorf("%w: %s", ErrAgentNotFound, card.ID)
}

// Spawn creates a new agent on the requested machine (local or remote).
func (f *FleetRegistry) Spawn(ctx context.Context, req SpawnRequest) (AgentCard, error) {
	if f.Local != nil && (req.Machine == "" || strings.EqualFold(req.Machine, f.Local.machineName()) || strings.EqualFold(req.Machine, "local")) {
		return f.Local.Spawn(ctx, req)
	}
	if f.Remote != nil {
		return f.Remote.Spawn(ctx, req)
	}
	return AgentCard{}, fmt.Errorf("%w: no spawn backend for machine %q", ErrAgentNotFound, req.Machine)
}

// FormatPrompt renders the live fleet into a concise block for the Assistant LLM.
func (f *FleetRegistry) FormatPrompt(cards []AgentCard) string {
	if len(cards) == 0 {
		return "(no live agents)\n"
	}
	focus := f.Focus()
	var b strings.Builder
	for _, c := range cards {
		mark := ""
		if c.ID == focus {
			mark = " [FOCUSED]"
		}
		fmt.Fprintf(&b, "- id=%s name=%q machine=%s state=%s", c.ID, c.Name, c.Machine, c.State)
		if c.Role != "" {
			fmt.Fprintf(&b, " role=%q", c.Role)
		}
		if c.Topic != "" {
			fmt.Fprintf(&b, " topic=%q", c.Topic)
		}
		if c.CurrentStep != "" {
			fmt.Fprintf(&b, " step=%q", c.CurrentStep)
		}
		if c.PendingGate != "" {
			fmt.Fprintf(&b, " PENDING_DECISION=%q", c.PendingGate)
		}
		if c.LastSummary != "" {
			fmt.Fprintf(&b, " last=%q", c.LastSummary)
		}
		b.WriteString(mark + "\n")
	}
	return b.String()
}
