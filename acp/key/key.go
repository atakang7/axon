// Package key is who a program is when it knocks: this machine's own Ed25519
// key, and the keys of its apps and agents, which the machine signs. Who is let
// in is for the daemon to say.
package key

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// What a caller can be.
const (
	Machine = "machine"
	App     = "app"
	Agent   = "agent"
)

// Dir is where this machine's key lives: AXON_KEY_DIR, or keys in Config.
func Dir() string {
	if dir := strings.TrimSpace(os.Getenv("AXON_KEY_DIR")); dir != "" {
		return dir
	}
	return filepath.Join(Config(), "keys")
}

// Config is the folder of axon's settings. Each program reads only the files in
// it that are its own.
func Config() string {
	dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "axon")
}

// Credentials is the file with your keys: $AXON_ENV, else beside the settings.
func Credentials() string {
	if path := strings.TrimSpace(os.Getenv("AXON_ENV")); path != "" {
		return path
	}
	return filepath.Join(Config(), ".env")
}

// Identity is one machine's Ed25519 keypair and self-signed X.509 certificate.
type Identity struct {
	Name string
	Pub  ed25519.PublicKey
	Priv ed25519.PrivateKey
	Cert tls.Certificate
}

// Generate creates a fresh in-memory Ed25519 identity for name.
func Generate(name string) (*Identity, error) {
	if strings.TrimSpace(name) == "" {
		name, _ = os.Hostname()
		if name == "" {
			name = "machine"
		}
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	return fromKey(name, priv, pub)
}

// LoadOrCreate loads this machine's protected private key from dir, or creates
// and seals a new one if none exists yet.
func LoadOrCreate(dir, name string) (*Identity, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	keyPath := filepath.Join(dir, "machine.key")
	if sealed, err := os.ReadFile(keyPath); err == nil && len(sealed) > 0 {
		raw, err := unsealKey(sealed)
		if err != nil {
			return nil, fmt.Errorf("key: unseal machine key: %w", err)
		}
		if len(raw) != ed25519.PrivateKeySize {
			return nil, errors.New("key: corrupted machine key length")
		}
		priv := ed25519.PrivateKey(raw)
		pub := priv.Public().(ed25519.PublicKey)
		return fromKey(name, priv, pub)
	}
	id, err := Generate(name)
	if err != nil {
		return nil, err
	}
	sealed, err := sealKey(id.Priv)
	if err != nil {
		return nil, fmt.Errorf("key: seal machine key: %w", err)
	}
	// Two programs may start together on a new machine: the first key stays.
	tmp := fmt.Sprintf("%s.%d.new", keyPath, os.Getpid())
	if err := os.WriteFile(tmp, sealed, 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(tmp)
	if err := os.Link(tmp, keyPath); err != nil {
		if _, have := os.Stat(keyPath); have != nil {
			return nil, err
		}
		return LoadOrCreate(dir, name)
	}
	return id, nil
}

func fromKey(name string, priv ed25519.PrivateKey, pub ed25519.PublicKey) (*Identity, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	now := time.Now().Add(-time.Minute)
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: name},
		NotBefore:             now,
		NotAfter:              now.Add(10 * 365 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{name, "localhost"},
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return nil, err
	}
	cert := tls.Certificate{
		Certificate: [][]byte{der},
		PrivateKey:  priv,
	}
	return &Identity{Name: name, Pub: pub, Priv: priv, Cert: cert}, nil
}

// PublicString encodes the public key as a single base64 token suitable for the
// approved-machines list.
func (id *Identity) PublicString() string {
	return base64.StdEncoding.EncodeToString(id.Pub)
}

// Fingerprint returns the short SHA-256 hex fingerprint of the public key.
func (id *Identity) Fingerprint() string {
	return FingerprintOf(id.Pub)
}

// FingerprintOf returns the SHA-256 hex fingerprint of an Ed25519 public key.
func FingerprintOf(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:16])
}

// ParsePublicKey decodes a base64-encoded Ed25519 public key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, err
	}
	if len(b) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("key: expected %d-byte Ed25519 public key, got %d", ed25519.PublicKeySize, len(b))
	}
	return ed25519.PublicKey(b), nil
}

// Save seals id's private key and writes it to dir/machine.key.
func Save(dir string, id *Identity) error {
	if id == nil || len(id.Priv) != ed25519.PrivateKeySize {
		return errors.New("key: invalid identity")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sealed, err := sealKey(id.Priv)
	if err != nil {
		return fmt.Errorf("key: seal machine key: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, "machine.key"), sealed, 0o600)
}

// As makes a key for the named app or agent of this machine. It lives only in
// this process and is signed by the machine, so a daemon knows both who calls
// and from where. Taking the machine back takes its apps and agents back too.
func (id *Identity) As(kind, name string) (*Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	now := time.Now().Add(-time.Minute)
	parent, err := x509.ParseCertificate(id.Cert.Certificate[0])
	if err != nil {
		return nil, err
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name, OrganizationalUnit: []string{kind}},
		NotBefore:    now,
		NotAfter:     now.Add(365 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
	}, parent, pub, id.Priv)
	if err != nil {
		return nil, err
	}
	// The machine's own certificate comes along, so a daemon that does not know
	// the machine yet can at least tell you which one is knocking.
	return &Identity{Name: name, Pub: pub, Priv: priv, Cert: tls.Certificate{Certificate: [][]byte{der, parent.Raw}, PrivateKey: priv}}, nil
}
