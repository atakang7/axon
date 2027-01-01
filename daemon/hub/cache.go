package hub

import (
	"crypto/ed25519"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// Cache is a machine's local signed-manifest store. It verifies the Hub's
// signature and refuses rollbacks to older versions, so the machine keeps
// working even when the Hub is offline.
type Cache struct {
	path   string
	hubPub ed25519.PublicKey
	mu     sync.RWMutex
	items  map[string]Manifest
}

// OpenCache loads any cached signed manifests from path (skipping any whose
// signature no longer verifies against hubPub).
func OpenCache(path string, hubPub ed25519.PublicKey) (*Cache, error) {
	c := &Cache{
		path:   path,
		hubPub: hubPub,
		items:  map[string]Manifest{},
	}
	if path != "" {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			var list []Manifest
			if json.Unmarshal(data, &list) == nil {
				for _, m := range list {
					if Verify(hubPub, m) == nil {
						c.items[m.Key()] = m
					}
				}
			}
		}
	}
	return c, nil
}

// Put verifies m's signature and rejects any version older than what is
// already cached for that member.
func (c *Cache) Put(m Manifest) error {
	if err := Verify(c.hubPub, m); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if cur, ok := c.items[m.Key()]; ok && m.Version < cur.Version {
		return ErrRollback
	}
	c.items[m.Key()] = m
	return c.saveLocked()
}

// Get returns a verified manifest from the local cache.
func (c *Cache) Get(key string) (Manifest, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	m, ok := c.items[key]
	return m, ok
}

func (c *Cache) saveLocked() error {
	if c.path == "" {
		return nil
	}
	_ = os.MkdirAll(filepath.Dir(c.path), 0o700)
	list := make([]Manifest, 0, len(c.items))
	for _, m := range c.items {
		list = append(list, m)
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(c.path, b, 0o600)
}
