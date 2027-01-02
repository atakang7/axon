package trust

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/internal/atomicfile"
)

// Waiting remembers the machines that knocked and have no yes yet, so you can
// say yes to one without copying its key by hand.
type Waiting struct {
	path string
	mu   sync.Mutex
}

// Knock is one machine waiting for a yes. Its name is only what it says.
type Knock struct {
	Name string    `json:"name"`
	Key  string    `json:"key"`
	Addr string    `json:"addr,omitempty"`
	At   time.Time `json:"at"`
}

// Pub is the key it showed.
func (k Knock) Pub() ed25519.PublicKey { pub, _ := key.ParsePublicKey(k.Key); return pub }

const (
	maxWaiting  = 20 // strangers cannot fill the disk
	waitingFor  = 7 * 24 * time.Hour
	knockAgain  = time.Hour
	maxNameRune = 40
)

// Add notes a machine. It reports whether it is new here.
func (w *Waiting) Add(name string, pub ed25519.PublicKey, addr string) bool {
	if w == nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	key, now := base64.StdEncoding.EncodeToString(pub), time.Now()
	all := w.read()
	for i, k := range all {
		if k.Key == key {
			if now.Sub(k.At) > knockAgain || k.Addr != addr {
				all[i].At, all[i].Addr = now, addr
				w.write(all)
			}
			return false
		}
	}
	if len(all) >= maxWaiting {
		all = all[1:]
	}
	w.write(append(all, Knock{Name: cleanName(name), Key: key, Addr: addr, At: now}))
	return true
}

// All lists who waits, oldest first.
func (w *Waiting) All() []Knock {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.read()
}

// Remove forgets a machine: it got its answer.
func (w *Waiting) Remove(pub ed25519.PublicKey) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	key := base64.StdEncoding.EncodeToString(pub)
	all := w.read()
	kept := all[:0:0]
	for _, k := range all {
		if k.Key != key {
			kept = append(kept, k)
		}
	}
	if len(kept) != len(all) {
		w.write(kept)
	}
}

func (w *Waiting) read() []Knock {
	data, err := os.ReadFile(w.path)
	if err != nil {
		return nil
	}
	var all, fresh []Knock
	_ = json.Unmarshal(data, &all)
	for _, k := range all {
		if time.Since(k.At) < waitingFor && k.Pub() != nil {
			fresh = append(fresh, k)
		}
	}
	return fresh
}

func (w *Waiting) write(all []Knock) {
	if data, err := json.MarshalIndent(all, "", "  "); err == nil {
		_ = atomicfile.Write(w.path, data, 0o600)
	}
}

// cleanName keeps a stranger's name to what fits one word of the list.
func cleanName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '-'
	}, strings.TrimSpace(name))
	if len(name) > maxNameRune {
		name = name[:maxNameRune]
	}
	if name == "" {
		name = "unnamed"
	}
	return name
}

// Approve lets a machine in: one that waits, by its name or fingerprint, or any
// by name and public key.
func (k *Keys) Approve(who, publicKey string) (Peer, error) {
	who = strings.TrimSpace(who)
	if who == "" {
		return Peer{}, errors.New("say which machine: axon key lists the ones waiting")
	}
	name, pub := who, ed25519.PublicKey(nil)
	if publicKey != "" {
		var err error
		if pub, err = key.ParsePublicKey(publicKey); err != nil {
			return Peer{}, err
		}
	} else {
		var match []Knock
		for _, w := range k.Waiting.All() {
			if strings.EqualFold(w.Name, who) || key.FingerprintOf(w.Pub()) == who {
				match = append(match, w)
			}
		}
		switch len(match) {
		case 0:
			return Peer{}, fmt.Errorf("no machine called %q is waiting; start axon env on it, or give its public key too", who)
		case 1:
			name, pub = match[0].Name, match[0].Pub()
		default:
			return Peer{}, fmt.Errorf("%d machines waiting are called %q; approve the right one by its fingerprint (axon key lists them)", len(match), who)
		}
	}
	// A new key under a known name is a different machine until you say so.
	for _, p := range k.Peers.All() {
		if strings.EqualFold(p.Name, name) && !p.Pub.Equal(pub) {
			return Peer{}, fmt.Errorf("%s is already approved with another key (%s); if it changed, run axon key revoke %s first", p.Name, p.Fingerprint, p.Name)
		}
	}
	if err := k.Peers.Approve(name, pub); err != nil {
		return Peer{}, err
	}
	k.Waiting.Remove(pub)
	return Peer{Name: name, Pub: pub, Fingerprint: key.FingerprintOf(pub)}, nil
}
