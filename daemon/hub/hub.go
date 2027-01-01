package hub

import (
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/daemon/trust"
	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// PendingRequest is an unapproved join or manifest-change request waiting for
// a trusted device to say yes.
type PendingRequest struct {
	ID          string    `json:"id"`
	Manifest    Manifest  `json:"manifest"`
	RequestedAt time.Time `json:"requested_at"`
}

// Backup is the portable snapshot of a Hub so another machine can take over.
type Backup struct {
	HubName      string                `json:"hub_name"`
	HubPriv      []byte                `json:"hub_priv"`
	Bootstrapped bool                  `json:"bootstrapped"`
	Members      map[string]Manifest   `json:"members"`
	History      map[string][]Manifest `json:"history,omitempty"`
	ExportedAt   time.Time             `json:"exported_at"`
}

// Hub is the single authority that approves, signs, versions, and lists every
// machine, app, and agent in the fleet.
type Hub struct {
	dir          string
	id           *trust.Identity
	mu           sync.Mutex
	seq          int
	bootstrapped bool
	members      map[string]Manifest
	history      map[string][]Manifest
	pending      map[string]PendingRequest
}

// Open opens or initializes a Hub in dir with its own Ed25519 identity.
func Open(dir, name string) (*Hub, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	id, err := trust.LoadOrCreate(dir, name)
	if err != nil {
		return nil, err
	}
	h := &Hub{
		dir:     dir,
		id:      id,
		members: map[string]Manifest{},
		history: map[string][]Manifest{},
		pending: map[string]PendingRequest{},
	}
	_ = h.load()
	return h, nil
}

// PublicKey returns the Hub's Ed25519 public key used to verify all manifests.
func (h *Hub) PublicKey() ed25519.PublicKey { return h.id.Pub }

// BootstrapFirst approves the very first trusted device while sitting at the
// Hub machine. Once used, this door closes permanently.
func (h *Hub) BootstrapFirst(m Manifest) (Manifest, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.bootstrapped {
		return Manifest{}, ErrBootstrapClosed
	}
	if !m.HasCapability("approve") {
		m.Can = append(m.Can, "approve")
	}
	signed, err := h.commitLocked(m)
	if err != nil {
		return Manifest{}, err
	}
	h.bootstrapped = true
	_ = h.saveLocked()
	return signed, nil
}

// RequestJoin submits a manifest (for a new member or a manifest change).
// Nothing is activated until a trusted member with "approve" approves it.
func (h *Hub) RequestJoin(m Manifest) (PendingRequest, error) {
	if err := validateKind(m.Kind); err != nil {
		return PendingRequest{}, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	req := PendingRequest{
		ID:          fmt.Sprintf("req-%d", h.seq),
		Manifest:    m,
		RequestedAt: time.Now().UTC(),
	}
	h.pending[req.ID] = req
	return req, nil
}

// Approve signs and activates a pending request if approverKey belongs to a
// trusted member whose manifest grants "approve".
func (h *Hub) Approve(approverKey, reqID string) (Manifest, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	approver, ok := h.members[approverKey]
	if !ok || !approver.HasCapability("approve") {
		return Manifest{}, ErrNotTrusted
	}
	req, ok := h.pending[reqID]
	if !ok {
		return Manifest{}, ErrNotPending
	}
	delete(h.pending, reqID)
	signed, err := h.commitLocked(req.Manifest)
	if err != nil {
		return Manifest{}, err
	}
	_ = h.saveLocked()
	return signed, nil
}

// Revoke removes a member from the Hub if approverKey has "approve" rights.
func (h *Hub) Revoke(approverKey, memberKey string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	approver, ok := h.members[approverKey]
	if !ok || !approver.HasCapability("approve") {
		return ErrNotTrusted
	}
	if _, exists := h.members[memberKey]; !exists {
		return ErrMemberNotFound
	}
	delete(h.members, memberKey)
	return h.saveLocked()
}

// Members returns every active signed member manifest, sorted by key.
func (h *Hub) Members() []Manifest {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Manifest, 0, len(h.members))
	for _, m := range h.members {
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}

// Get returns the active signed manifest for key ("kind:name").
func (h *Hub) Get(key string) (Manifest, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	m, ok := h.members[key]
	return m, ok
}

// History returns all signed versions of a member manifest in ascending order.
func (h *Hub) History(key string) []Manifest {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]Manifest(nil), h.history[key]...)
}

// Rollback creates a new monotonically higher signed version carrying the
// content of an older version targetVersion (so versions never move backwards).
func (h *Hub) Rollback(approverKey, memberKey string, targetVersion int) (Manifest, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	approver, ok := h.members[approverKey]
	if !ok || !approver.HasCapability("approve") {
		return Manifest{}, ErrNotTrusted
	}
	for _, old := range h.history[memberKey] {
		if old.Version == targetVersion {
			next := old
			next.Version = 0 // commitLocked assigns current+1
			next.Signature = ""
			next.IssuedAt = time.Now().UTC()
			signed, err := h.commitLocked(next)
			if err != nil {
				return Manifest{}, err
			}
			_ = h.saveLocked()
			return signed, nil
		}
	}
	return Manifest{}, ErrMemberNotFound
}

// ExportBackup serializes the Hub's state and signing key so another machine
// can become the Hub.
func (h *Hub) ExportBackup() ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return json.MarshalIndent(Backup{
		HubName:      h.id.Name,
		HubPriv:      append([]byte(nil), h.id.Priv...),
		Bootstrapped: h.bootstrapped,
		Members:      h.members,
		History:      h.history,
		ExportedAt:   time.Now().UTC(),
	}, "", "  ")
}

// RestoreFromBackup initializes a Hub in dir from an exported backup.
func RestoreFromBackup(dir string, raw []byte) (*Hub, error) {
	var b Backup
	if err := json.Unmarshal(raw, &b); err != nil {
		return nil, err
	}
	if len(b.HubPriv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("hub: invalid backup private key")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	priv := ed25519.PrivateKey(b.HubPriv)
	pub := priv.Public().(ed25519.PublicKey)
	id := &trust.Identity{Name: b.HubName, Priv: priv, Pub: pub}
	h := &Hub{
		dir:          dir,
		id:           id,
		bootstrapped: b.Bootstrapped,
		members:      b.Members,
		history:      b.History,
		pending:      map[string]PendingRequest{},
	}
	if h.members == nil {
		h.members = map[string]Manifest{}
	}
	if h.history == nil {
		h.history = map[string][]Manifest{}
	}
	if err := h.saveLocked(); err != nil {
		return nil, err
	}
	return h, nil
}

func (h *Hub) commitLocked(m Manifest) (Manifest, error) {
	key := m.Key()
	if cur, exists := h.members[key]; exists {
		if m.Version > 0 && m.Version <= cur.Version {
			return Manifest{}, ErrRollback
		}
		if m.Version == 0 {
			m.Version = cur.Version + 1
		}
	} else if m.Version < 1 {
		m.Version = 1
	}
	signed, err := Sign(h.id.Priv, m)
	if err != nil {
		return Manifest{}, err
	}
	h.members[key] = signed
	h.history[key] = append(h.history[key], signed)
	return signed, nil
}

type hubStateFile struct {
	Bootstrapped bool                  `json:"bootstrapped"`
	Members      map[string]Manifest   `json:"members"`
	History      map[string][]Manifest `json:"history,omitempty"`
}

func (h *Hub) statePath() string { return filepath.Join(h.dir, "hub-state.json") }

func (h *Hub) load() error {
	b, err := os.ReadFile(h.statePath())
	if err != nil {
		return err
	}
	var st hubStateFile
	if err := json.Unmarshal(b, &st); err != nil {
		return err
	}
	h.bootstrapped = st.Bootstrapped
	if st.Members != nil {
		h.members = st.Members
	}
	if st.History != nil {
		h.history = st.History
	}
	return nil
}

func (h *Hub) saveLocked() error {
	b, err := json.MarshalIndent(hubStateFile{
		Bootstrapped: h.bootstrapped,
		Members:      h.members,
		History:      h.history,
	}, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(h.statePath(), b, 0o600)
}
