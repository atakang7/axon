package trust

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/internal/atomicfile"
)

// Peer is one approved machine in the trust list.
type Peer struct {
	Name        string
	Pub         ed25519.PublicKey
	Fingerprint string
}

// List holds the approved peer public keys. Removing one machine crosses out
// one line and takes effect immediately without touching any other machine.
type List struct {
	path    string
	mu      sync.RWMutex
	byFP    map[string]Peer
	names   map[string]string // lower(name) -> fingerprint
	modTime time.Time
	size    int64
}

// NewList creates an in-memory trust list (or file-backed if path is non-empty).
func NewList(path string) (*List, error) {
	l := &List{
		path:  path,
		byFP:  map[string]Peer{},
		names: map[string]string{},
	}
	if path != "" {
		if err := l.reload(); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}
	return l, nil
}

// Approve adds or updates an approved peer and persists the list if file-backed.
func (l *List) Approve(name string, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("trust: invalid public key length %d", len(pub))
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = key.FingerprintOf(pub)[:8]
	}
	fp := key.FingerprintOf(pub)
	l.maybeReload()
	l.mu.Lock()
	defer l.mu.Unlock()
	if oldFP, ok := l.names[strings.ToLower(name)]; ok && oldFP != fp {
		delete(l.byFP, oldFP)
	}
	l.byFP[fp] = Peer{Name: name, Pub: append(ed25519.PublicKey(nil), pub...), Fingerprint: fp}
	l.names[strings.ToLower(name)] = fp
	return l.saveLocked()
}

// Revoke removes a peer by name or fingerprint. Returns true if removed.
func (l *List) Revoke(nameOrFP string) (bool, error) {
	target := strings.TrimSpace(nameOrFP)
	l.maybeReload()
	l.mu.Lock()
	defer l.mu.Unlock()
	fp := target
	if mapped, ok := l.names[strings.ToLower(target)]; ok {
		fp = mapped
	}
	p, ok := l.byFP[fp]
	if !ok {
		return false, nil
	}
	delete(l.byFP, fp)
	delete(l.names, strings.ToLower(p.Name))
	return true, l.saveLocked()
}

// Lookup returns the approved peer matching pub, if any. If the list is
// file-backed and was modified on disk (e.g. by `axon key revoke` in another
// process), it reloads before answering so revocations take effect immediately.
func (l *List) Lookup(pub ed25519.PublicKey) (Peer, bool) {
	if len(pub) != ed25519.PublicKeySize {
		return Peer{}, false
	}
	l.maybeReload()
	fp := key.FingerprintOf(pub)
	l.mu.RLock()
	defer l.mu.RUnlock()
	p, ok := l.byFP[fp]
	return p, ok
}

// All returns all currently approved peers sorted by name.
func (l *List) All() []Peer {
	l.maybeReload()
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]Peer, 0, len(l.byFP))
	for _, p := range l.byFP {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (l *List) maybeReload() {
	if l.path == "" {
		return
	}
	st, err := os.Stat(l.path)
	if err != nil {
		if os.IsNotExist(err) {
			l.mu.Lock()
			l.byFP = map[string]Peer{}
			l.names = map[string]string{}
			l.modTime = time.Time{}
			l.size = 0
			l.mu.Unlock()
		}
		return
	}
	l.mu.RLock()
	changed := !st.ModTime().Equal(l.modTime) || st.Size() != l.size || time.Since(l.modTime) < 2*time.Second
	l.mu.RUnlock()
	if !changed {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_ = l.reload()
}

func (l *List) reload() error {
	st, err := os.Stat(l.path)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(l.path)
	if err != nil {
		return err
	}
	byFP := map[string]Peer{}
	names := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pub, err := key.ParsePublicKey(fields[1])
		if err != nil {
			continue
		}
		fp := key.FingerprintOf(pub)
		byFP[fp] = Peer{Name: fields[0], Pub: pub, Fingerprint: fp}
		names[strings.ToLower(fields[0])] = fp
	}
	l.byFP = byFP
	l.names = names
	l.modTime = st.ModTime()
	l.size = st.Size()
	return nil
}

func (l *List) saveLocked() error {
	if l.path == "" {
		return nil
	}
	peers := make([]Peer, 0, len(l.byFP))
	for _, p := range l.byFP {
		peers = append(peers, p)
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].Name < peers[j].Name })
	var b strings.Builder
	for _, p := range peers {
		fmt.Fprintf(&b, "%s %s\n", p.Name, base64.StdEncoding.EncodeToString(p.Pub))
	}
	if err := atomicfile.Write(l.path, []byte(b.String()), 0o600); err != nil {
		return err
	}
	if st, err := os.Stat(l.path); err == nil {
		l.modTime = st.ModTime()
		l.size = st.Size()
	}
	return nil
}
