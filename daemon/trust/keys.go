// Package trust is who this machine lets in: the keys you approved, the ones
// still waiting, and the mutual TLS that checks them. Neither loopback nor the
// network it came over counts as proof.
package trust

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/node"
)

// Keys is this machine's ring: its own key, the machines you said yes to, and
// the ones still waiting for a yes. Every program on this machine opens the
// same ring, so there is nothing to copy between them.
type Keys struct {
	Self    *key.Identity
	Peers   *List
	Waiting *Waiting

	machine *key.Identity // signs Self when Self is an app or an agent
}

// Open opens the ring in dir ("" for key.Dir), making this machine's key the first
// time.
func Open(dir, name string) (*Keys, error) {
	if dir == "" {
		dir = key.Dir()
	}
	id, err := key.LoadOrCreate(dir, name)
	if err != nil {
		return nil, err
	}
	peers, err := NewList(filepath.Join(dir, "peers.txt"))
	if err != nil {
		return nil, err
	}
	return &Keys{Self: id, Peers: peers, Waiting: &Waiting{path: filepath.Join(dir, "waiting.json")}, machine: id}, nil
}

// As returns the ring as the named app or agent of this machine. It gets a
// fresh key that lives only in this process, signed by the machine, so a
// daemon knows both who calls and from where. Taking the machine back takes
// its apps and agents back with it.
func (k *Keys) As(kind, name string) (*Keys, error) {
	id, err := k.machine.As(kind, name)
	if err != nil {
		return nil, err
	}
	as := *k
	as.Self = id
	return &as, nil
}

// IsSelf reports whether pub is this machine's own key.
func (k *Keys) IsSelf(pub ed25519.PublicKey) bool { return k.machine.Pub.Equal(pub) }

// Name returns the approved name of the machine holding pub.
func (k *Keys) Name(pub ed25519.PublicKey) (string, bool) {
	if k.machine.Pub.Equal(pub) {
		return k.machine.Name, true
	}
	p, ok := k.Peers.Lookup(pub)
	return p.Name, ok
}

// Who says who holds cert: a machine you approved (or this one), or an app or
// agent signed by such a machine.
func (k *Keys) Who(cert *x509.Certificate) (node.PeerIdentity, error) {
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		return node.PeerIdentity{}, node.ErrUnauthorized
	}
	if name, ok := k.Name(pub); ok {
		return node.PeerIdentity{Subject: name, Kind: key.Machine, Machine: name, Local: k.machine.Pub.Equal(pub), Source: "key"}, nil
	}
	if len(cert.Subject.OrganizationalUnit) != 1 || cert.Subject.CommonName == "" || time.Now().After(cert.NotAfter) {
		return node.PeerIdentity{}, node.ErrUnauthorized
	}
	kind := cert.Subject.OrganizationalUnit[0]
	if kind != key.App && kind != key.Agent {
		return node.PeerIdentity{}, node.ErrUnauthorized
	}
	signers := append([]Peer{{Name: k.machine.Name, Pub: k.machine.Pub}}, k.Peers.All()...)
	for _, m := range signers {
		if ed25519.Verify(m.Pub, cert.RawTBSCertificate, cert.Signature) {
			return node.PeerIdentity{Subject: cert.Subject.CommonName, Kind: kind, Machine: m.Name, Local: m.Pub.Equal(k.machine.Pub), Source: "key"}, nil
		}
	}
	return node.PeerIdentity{}, node.ErrUnauthorized
}

// Authenticate checks the key behind r on every request, so taking a machine
// back works at once, on connections that are already open too. Neither
// loopback nor the network it came over counts.
func (k *Keys) Authenticate(r *http.Request) (node.PeerIdentity, error) {
	if k == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return node.PeerIdentity{}, node.ErrUnauthorized
	}
	id, err := k.Who(r.TLS.PeerCertificates[0])
	id.Addr, _, _ = net.SplitHostPort(r.RemoteAddr)
	return id, err
}

// ServerTLS is the daemon's side of a connection. Any key may connect, so a new
// machine can ask to join; what it may do is decided per request.
func (k *Keys) ServerTLS() *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{k.machine.Cert},
		ClientAuth:   tls.RequireAnyClientCert,
	}
}

// ClientTLS is the caller's side: it sends nothing to a machine whose key you
// did not approve.
func (k *Keys) ClientTLS() *tls.Config {
	cfg := k.LookingTLS()
	cfg.VerifyConnection = func(s tls.ConnectionState) error {
		if len(s.PeerCertificates) == 0 {
			return errors.New("trust: the other side showed no key")
		}
		pub, _ := s.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
		if _, ok := k.Name(pub); !ok {
			return fmt.Errorf("the machine there is not approved here (key %s): run axon key", key.FingerprintOf(pub))
		}
		return nil
	}
	return cfg
}

// LookingTLS connects to any machine, only to ask its name and key. Nothing of
// yours may be sent over it.
func (k *Keys) LookingTLS() *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{k.Self.Cert},
		InsecureSkipVerify: true, // machines sign their own certificates; the key itself is checked
	}
}

// Client is an HTTP client that shows this key and only talks to approved
// machines. A zero timeout waits as long as the work takes.
func (k *Keys) Client(timeout time.Duration) *http.Client {
	if k == nil {
		return &http.Client{Transport: noKey{}}
	}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	t.TLSClientConfig = k.ClientTLS()
	return &http.Client{Transport: t, Timeout: timeout}
}

// noKey is the road of a caller whose key could not be opened: there is none.
type noKey struct{}

func (noKey) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("axon: this machine's key could not be opened")
}

// Knocking is the machine behind a request that Authenticate refused, for the
// waiting list. ok is false when the request proves no machine.
func (k *Keys) Knocking(r *http.Request) (name string, pub ed25519.PublicKey, ok bool) {
	if k == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return "", nil, false
	}
	cert := r.TLS.PeerCertificates[0]
	if len(cert.Subject.OrganizationalUnit) > 0 { // an app or agent: its machine signed it
		if len(r.TLS.PeerCertificates) < 2 {
			return "", nil, false
		}
		machine := r.TLS.PeerCertificates[1]
		pub, _ := machine.PublicKey.(ed25519.PublicKey)
		if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, cert.RawTBSCertificate, cert.Signature) {
			return "", nil, false
		}
		cert = machine
	}
	pub, ok = cert.PublicKey.(ed25519.PublicKey)
	return cert.Subject.CommonName, pub, ok
}

// URL is where the daemon at addr (host:port) answers.
func URL(addr string) string { return "https://" + addr }
