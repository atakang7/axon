package hub

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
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
	Revoked      map[string]Revocation `json:"revoked,omitempty"`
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
	revoked      map[string]Revocation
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
		revoked: map[string]Revocation{},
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

// Revoke removes a member from the Hub if approverKey has "approve" rights
// and records a signed revocation tombstone so offline caches reject it too.
func (h *Hub) Revoke(approverKey, memberKey string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	approver, ok := h.members[approverKey]
	if !ok || !approver.HasCapability("approve") {
		return ErrNotTrusted
	}
	cur, exists := h.members[memberKey]
	if !exists {
		return ErrMemberNotFound
	}
	rev, err := SignRevocation(h.id.Priv, cur.Key(), cur.Version+1)
	if err != nil {
		return err
	}
	delete(h.members, memberKey)
	if h.revoked == nil {
		h.revoked = map[string]Revocation{}
	}
	h.revoked[cur.Key()] = rev
	return h.saveLocked()
}

// Revocations returns all signed revocation tombstones sorted by key.
func (h *Hub) Revocations() []Revocation {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Revocation, 0, len(h.revoked))
	for _, r := range h.revoked {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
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
		Revoked:      h.revoked,
		ExportedAt:   time.Now().UTC(),
	}, "", "  ")
}

type encryptedBackupEnvelope struct {
	Version    int    `json:"v"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iter"`
	Salt       string `json:"salt"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ct"`
}

const backupKDFParamsIter = 200_000

// ExportEncryptedBackup encrypts the Hub's state and signing key with
// PBKDF2-HMAC-SHA256 + AES-256-GCM so no private key or member state appears
// in plain text on disk.
func (h *Hub) ExportEncryptedBackup(passphrase string) ([]byte, error) {
	if strings.TrimSpace(passphrase) == "" {
		return nil, errors.New("hub: backup passphrase is required")
	}
	plain, err := h.ExportBackup()
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	key, err := pbkdf2.Key(sha256.New, passphrase, salt, backupKDFParamsIter, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, nonce, plain, []byte("axon-hub-backup-v1"))
	env := encryptedBackupEnvelope{
		Version:    1,
		KDF:        "pbkdf2-sha256",
		Iterations: backupKDFParamsIter,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		Ciphertext: base64.StdEncoding.EncodeToString(ct),
	}
	return json.MarshalIndent(env, "", "  ")
}

// RestoreEncryptedBackup decrypts a passphrase-protected backup and restores
// the Hub into dir.
func RestoreEncryptedBackup(dir string, raw []byte, passphrase string) (*Hub, error) {
	if strings.TrimSpace(passphrase) == "" {
		return nil, errors.New("hub: backup passphrase is required")
	}
	var env encryptedBackupEnvelope
	if err := json.Unmarshal(raw, &env); err != nil || env.Ciphertext == "" {
		return nil, errors.New("hub: invalid encrypted backup format")
	}
	salt, err := base64.StdEncoding.DecodeString(env.Salt)
	if err != nil || len(salt) < 8 {
		return nil, errors.New("hub: invalid backup salt")
	}
	nonce, err := base64.StdEncoding.DecodeString(env.Nonce)
	if err != nil {
		return nil, errors.New("hub: invalid backup nonce")
	}
	ct, err := base64.StdEncoding.DecodeString(env.Ciphertext)
	if err != nil {
		return nil, errors.New("hub: invalid backup ciphertext")
	}
	iter := env.Iterations
	if iter < 10_000 {
		return nil, errors.New("hub: invalid backup kdf iterations")
	}
	key, err := pbkdf2.Key(sha256.New, passphrase, salt, iter, 32)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, ct, []byte("axon-hub-backup-v1"))
	if err != nil {
		return nil, errors.New("hub: wrong backup passphrase or corrupted backup")
	}
	return RestoreFromBackup(dir, plain)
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
	if err := trust.Save(dir, id); err != nil {
		return nil, err
	}
	h := &Hub{
		dir:          dir,
		id:           id,
		bootstrapped: b.Bootstrapped,
		members:      b.Members,
		history:      b.History,
		revoked:      b.Revoked,
		pending:      map[string]PendingRequest{},
	}
	if h.members == nil {
		h.members = map[string]Manifest{}
	}
	if h.history == nil {
		h.history = map[string][]Manifest{}
	}
	if h.revoked == nil {
		h.revoked = map[string]Revocation{}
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
	} else if rev, wasRevoked := h.revoked[key]; wasRevoked {
		if m.Version < rev.MinVersion {
			m.Version = rev.MinVersion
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
	Revoked      map[string]Revocation `json:"revoked,omitempty"`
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
	if st.Revoked != nil {
		h.revoked = st.Revoked
	}
	return nil
}

func (h *Hub) saveLocked() error {
	b, err := json.MarshalIndent(hubStateFile{
		Bootstrapped: h.bootstrapped,
		Members:      h.members,
		History:      h.history,
		Revoked:      h.revoked,
	}, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(h.statePath(), b, 0o600)
}
