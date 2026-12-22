package axon

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sync"
)

// Anyone on the same Wi-Fi can answer like a daemon. So a machine that was
// only found there must show that it knows the token before it gets the token,
// a command, a file, or a place among the user's results. It shows it without
// saying it: it signs a number the caller made up, together with the address
// it was called at, so another machine cannot pass a real daemon's answer on
// as its own.

const (
	envAskHeader = "X-Axon-Env-Ask"
	envAskMax    = 128
)

var envKeys sync.Map // token → *envKey

type envKey struct {
	once sync.Once
	key  []byte
}

// envProof signs ask for the address at. The key is slow to make, so that the
// answers do not help anyone guess a short token.
func envProof(token, ask, at string) string {
	ap, err := netip.ParseAddrPort(at)
	if token == "" || ask == "" || len(ask) > envAskMax || err != nil {
		return ""
	}
	v, _ := envKeys.LoadOrStore(token, &envKey{})
	k := v.(*envKey)
	k.once.Do(func() { k.key, _ = pbkdf2.Key(sha256.New, token, []byte("axon env"), 600_000, 32) })
	if k.key == nil {
		return ""
	}
	mac := hmac.New(sha256.New, k.key)
	mac.Write([]byte(ask + "\n" + netip.AddrPortFrom(ap.Addr().Unmap().WithZone(""), ap.Port()).String()))
	return hex.EncodeToString(mac.Sum(nil))
}

// prove answers a caller that asks whether this daemon knows the token.
func (d *EnvDaemon) prove(r *http.Request) string {
	at, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if at == nil {
		return ""
	}
	return envProof(d.Token, r.Header.Get(envAskHeader), at.String())
}

// vouched reports an address that needs no proof: this machine, the user's
// tailnet, or one the user named.
func (e *Envs) vouched(addr string) bool {
	return trustedPeer(addr) || slices.Contains(e.Addrs, addr)
}

// ask makes the number for one address, or "" when there is nothing to ask.
func (e *Envs) ask(addr string) string {
	if e.Token == "" || e.vouched(addr) {
		return ""
	}
	return rand.Text()
}

// Known reports whether the daemon is one the user's machines can trust, and
// not just something on the network that answers like one.
func (st EnvStatus) Known() bool { return st.known }

func (st *EnvStatus) check(e *Envs, ask string) {
	st.known = e.vouched(st.Addr)
	if !st.known && ask != "" && st.Proof != "" {
		st.known = hmac.Equal([]byte(st.Proof), []byte(envProof(e.Token, ask, st.Addr)))
	}
	st.Proof = ""
}
