package trust

import (
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/http"

	"github.com/atakang7/axon/v2/daemon/node"
)

// MTLSAuth authenticates inbound HTTPS requests by checking the peer's client
// certificate public key against List on EVERY request. Neither loopback nor
// network location counts as proof, and revoking a peer refuses it immediately
// even on an already-open keep-alive TLS connection.
type MTLSAuth struct {
	Peers *List
}

func (a MTLSAuth) Authenticate(r *http.Request) (node.PeerIdentity, error) {
	if a.Peers == nil || r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		return node.PeerIdentity{}, node.ErrUnauthorized
	}
	pub, ok := r.TLS.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return node.PeerIdentity{}, node.ErrUnauthorized
	}
	peer, ok := a.Peers.Lookup(pub)
	if !ok {
		return node.PeerIdentity{}, node.ErrUnauthorized
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return node.PeerIdentity{
		Subject: peer.Name,
		Source:  "mtls",
		Addr:    host,
	}, nil
}

// ServerTLSConfig returns a mutual-TLS server config that requires every caller
// to present a certificate whose Ed25519 public key is approved in peers.
func ServerTLSConfig(self *Identity, peers *List) *tls.Config {
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{self.Cert},
		ClientAuth:   tls.RequireAnyClientCert,
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			return verifyRawCert(rawCerts, peers)
		},
	}
}

// ClientTLSConfig returns a mutual-TLS client config that presents self's
// certificate and verifies the server's Ed25519 public key against peers.
func ClientTLSConfig(self *Identity, peers *List) *tls.Config {
	return &tls.Config{
		MinVersion:         tls.VersionTLS13,
		Certificates:       []tls.Certificate{self.Cert},
		InsecureSkipVerify: true, // self-signed machine certs verified by exact Ed25519 key pin below
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			return verifyRawCert(rawCerts, peers)
		},
	}
}

func verifyRawCert(rawCerts [][]byte, peers *List) error {
	if peers == nil || len(rawCerts) == 0 {
		return errors.New("trust: missing peer certificate")
	}
	cert, err := x509.ParseCertificate(rawCerts[0])
	if err != nil {
		return err
	}
	pub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok {
		return errors.New("trust: peer key is not Ed25519")
	}
	if _, ok := peers.Lookup(pub); !ok {
		return node.ErrUnauthorized
	}
	return nil
}
