package hub

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/atakang7/axon/v2/daemon/internal/atomicfile"
)

// Cache is a machine's local signed-manifest store. It verifies the Hub's
// signature, enforces signed revocations, and refuses rollbacks to older
// versions, so the machine keeps working even when the Hub is offline.
type Cache struct {
	path    string
	hubPub  ed25519.PublicKey
	mu      sync.RWMutex
	items   map[string]Manifest
	revoked map[string]Revocation
}

type cacheFile struct {
	HubPub      string       `json:"hub_pub,omitempty"`
	Items       []Manifest   `json:"items,omitempty"`
	Revocations []Revocation `json:"revocations,omitempty"`
}

// OpenCache loads any cached signed manifests and revocations from path
// (skipping any whose signature no longer verifies against hubPub).
func OpenCache(path string, hubPub ed25519.PublicKey) (*Cache, error) {
	c := &Cache{
		path:    path,
		hubPub:  hubPub,
		items:   map[string]Manifest{},
		revoked: map[string]Revocation{},
	}
	if path != "" {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			var cf cacheFile
			if json.Unmarshal(data, &cf) == nil && (cf.HubPub != "" || len(cf.Items) > 0 || len(cf.Revocations) > 0) {
				if len(c.hubPub) == 0 && cf.HubPub != "" {
					if rawPub, err := base64.StdEncoding.DecodeString(cf.HubPub); err == nil && len(rawPub) == ed25519.PublicKeySize {
						c.hubPub = ed25519.PublicKey(rawPub)
					}
				}
				for _, r := range cf.Revocations {
					if VerifyRevocation(c.hubPub, r) == nil {
						c.revoked[r.Key] = r
					}
				}
				for _, m := range cf.Items {
					if Verify(c.hubPub, m) == nil && !c.isRevokedLocked(m.Key(), m.Version) {
						c.items[m.Key()] = m
					}
				}
			} else {
				var list []Manifest
				if json.Unmarshal(data, &list) == nil {
					for _, m := range list {
						if Verify(c.hubPub, m) == nil {
							c.items[m.Key()] = m
						}
					}
				}
			}
		}
	}
	return c, nil
}

// OpenCacheFile opens a previously synced offline cache file using the Hub
// public key recorded inside it.
func OpenCacheFile(path string) (*Cache, error) {
	c, err := OpenCache(path, nil)
	if err != nil {
		return nil, err
	}
	if len(c.hubPub) != ed25519.PublicKeySize {
		return nil, errors.New("hub: offline cache has no valid hub public key")
	}
	return c, nil
}

// Put verifies m's signature, rejects revoked members, and rejects any version
// older than what is already cached for that member.
func (c *Cache) Put(m Manifest) error {
	if err := Verify(c.hubPub, m); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.isRevokedLocked(m.Key(), m.Version) {
		return ErrRevoked
	}
	if cur, ok := c.items[m.Key()]; ok && m.Version < cur.Version {
		return ErrRollback
	}
	c.items[m.Key()] = m
	return c.saveLocked()
}

// ApplyRevocation verifies a Hub-signed revocation tombstone, stores it, and
// removes any revoked manifest from the local cache.
func (c *Cache) ApplyRevocation(r Revocation) error {
	if err := VerifyRevocation(c.hubPub, r); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cur, ok := c.revoked[r.Key]; !ok || r.MinVersion > cur.MinVersion {
		c.revoked[r.Key] = r
	}
	if cur, ok := c.items[r.Key]; ok && cur.Version < c.revoked[r.Key].MinVersion {
		delete(c.items, r.Key)
	}
	return c.saveLocked()
}

// SyncFromHub pulls all active signed manifests and signed revocations from h
// into the offline cache.
func (c *Cache) SyncFromHub(h *Hub) error {
	c.mu.Lock()
	c.hubPub = h.PublicKey()
	c.mu.Unlock()
	for _, r := range h.Revocations() {
		if err := c.ApplyRevocation(r); err != nil {
			return err
		}
	}
	for _, m := range h.Members() {
		if err := c.Put(m); err != nil && !errors.Is(err, ErrRollback) {
			return err
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.saveLocked()
}

// Get returns a verified, non-revoked manifest from the local cache.
func (c *Cache) Get(key string) (Manifest, bool) {
	key = strings.ToLower(strings.TrimSpace(key))
	c.mu.RLock()
	defer c.mu.RUnlock()
	m, ok := c.items[key]
	if !ok {
		return Manifest{}, false
	}
	if c.isRevokedLocked(key, m.Version) {
		return Manifest{}, false
	}
	if Verify(c.hubPub, m) != nil {
		return Manifest{}, false
	}
	return m, true
}

func (c *Cache) isRevokedLocked(key string, version int) bool {
	r, ok := c.revoked[strings.ToLower(strings.TrimSpace(key))]
	return ok && version < r.MinVersion
}

func (c *Cache) saveLocked() error {
	if c.path == "" {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(c.path), 0o700)
	items := make([]Manifest, 0, len(c.items))
	for _, m := range c.items {
		items = append(items, m)
	}
	revs := make([]Revocation, 0, len(c.revoked))
	for _, r := range c.revoked {
		revs = append(revs, r)
	}
	cf := cacheFile{
		Items:       items,
		Revocations: revs,
	}
	if len(c.hubPub) == ed25519.PublicKeySize {
		cf.HubPub = base64.StdEncoding.EncodeToString(c.hubPub)
	}
	b, err := json.MarshalIndent(cf, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(c.path, b, 0o600)
}
