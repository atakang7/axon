// Package hub implements the Axon Hub: one signed-manifest registry and join
// flow for machines, apps, and agents.
package hub

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

var (
	ErrBadSignature    = errors.New("hub: manifest signature is missing or invalid")
	ErrRollback        = errors.New("hub: manifest version rollback refused")
	ErrRevoked         = errors.New("hub: member has been revoked")
	ErrBootstrapClosed = errors.New("hub: first-device bootstrap door is already closed")
	ErrNotPending      = errors.New("hub: no pending join request with that id")
	ErrNotTrusted      = errors.New("hub: approver is not a trusted member with approve rights")
	ErrUnknownKind     = errors.New("hub: kind must be app, agent, or machine")
	ErrMemberNotFound  = errors.New("hub: member not found")
)

// Revocation is a Hub-signed tombstone invalidating all versions of Key below MinVersion.
type Revocation struct {
	Key        string    `json:"key"`
	MinVersion int       `json:"min_version"`
	RevokedAt  time.Time `json:"revoked_at"`
	Signature  string    `json:"signature,omitempty"`
}

func (r Revocation) canonicalBytes() ([]byte, error) {
	cp := r
	cp.Signature = ""
	cp.RevokedAt = cp.RevokedAt.UTC().Truncate(time.Second)
	return json.Marshal(cp)
}

// SignRevocation signs a revocation tombstone with hubPriv.
func SignRevocation(hubPriv ed25519.PrivateKey, key string, minVersion int) (Revocation, error) {
	r := Revocation{
		Key:        strings.ToLower(strings.TrimSpace(key)),
		MinVersion: minVersion,
		RevokedAt:  time.Now().UTC().Truncate(time.Second),
	}
	payload, err := r.canonicalBytes()
	if err != nil {
		return Revocation{}, err
	}
	r.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(hubPriv, payload))
	return r, nil
}

// VerifyRevocation checks that r carries a valid Ed25519 signature from hubPub.
func VerifyRevocation(hubPub ed25519.PublicKey, r Revocation) error {
	if len(hubPub) != ed25519.PublicKeySize || strings.TrimSpace(r.Signature) == "" {
		return ErrBadSignature
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(r.Signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrBadSignature
	}
	payload, err := r.canonicalBytes()
	if err != nil {
		return ErrBadSignature
	}
	if !ed25519.Verify(hubPub, payload, sig) {
		return ErrBadSignature
	}
	return nil
}

// Kind identifies what a member manifest describes.
type Kind string

const (
	KindMachine Kind = "machine"
	KindApp     Kind = "app"
	KindAgent   Kind = "agent"
)

// Manifest is the unified signed declaration for a machine, app, or agent.
type Manifest struct {
	Kind      Kind              `json:"kind"`
	Name      string            `json:"name"`
	Version   int               `json:"version"`
	From      string            `json:"from,omitempty"`       // parent agent name@version (piece 19)
	PublicKey string            `json:"public_key,omitempty"` // base64 Ed25519 pubkey for machines/apps
	Can       []string          `json:"can,omitempty"`        // e.g. ["read", "send", "approve", "settings"]
	Rules     map[string]string `json:"rules,omitempty"`      // e.g. {"internet":"free","devices":"ask","outside":"never"}
	Body      string            `json:"body,omitempty"`       // optional full agent YAML payload
	IssuedAt  time.Time         `json:"issued_at"`
	Signature string            `json:"signature,omitempty"` // base64 Ed25519 signature by Hub
}

// Key returns the unique registry key for this member ("kind:name").
func (m Manifest) Key() string {
	return string(m.Kind) + ":" + strings.ToLower(strings.TrimSpace(m.Name))
}

// HasCapability reports whether the manifest lists cap in Can.
func (m Manifest) HasCapability(cap string) bool {
	for _, c := range m.Can {
		if strings.EqualFold(c, cap) {
			return true
		}
	}
	return false
}

// canonicalBytes returns a deterministic JSON payload covering every field
// except Signature, so changing even one letter invalidates the signature.
func (m Manifest) canonicalBytes() ([]byte, error) {
	cp := m
	cp.Signature = ""
	cp.IssuedAt = cp.IssuedAt.UTC().Truncate(time.Second)
	if len(cp.Can) > 0 {
		cp.Can = append([]string(nil), cp.Can...)
		sort.Strings(cp.Can)
	}
	return json.Marshal(cp)
}

// Sign signs m with hubPriv and returns the signed copy.
func Sign(hubPriv ed25519.PrivateKey, m Manifest) (Manifest, error) {
	if err := validateKind(m.Kind); err != nil {
		return Manifest{}, err
	}
	if strings.TrimSpace(m.Name) == "" {
		return Manifest{}, errors.New("hub: manifest name is required")
	}
	if m.Version < 1 {
		m.Version = 1
	}
	if m.IssuedAt.IsZero() {
		m.IssuedAt = time.Now().UTC()
	}
	m.IssuedAt = m.IssuedAt.UTC().Truncate(time.Second)
	payload, err := m.canonicalBytes()
	if err != nil {
		return Manifest{}, err
	}
	sig := ed25519.Sign(hubPriv, payload)
	m.Signature = base64.StdEncoding.EncodeToString(sig)
	return m, nil
}

// Verify checks that m carries a valid Ed25519 signature from hubPub.
func Verify(hubPub ed25519.PublicKey, m Manifest) error {
	if len(hubPub) != ed25519.PublicKeySize || strings.TrimSpace(m.Signature) == "" {
		return ErrBadSignature
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(m.Signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrBadSignature
	}
	payload, err := m.canonicalBytes()
	if err != nil {
		return ErrBadSignature
	}
	if !ed25519.Verify(hubPub, payload, sig) {
		return ErrBadSignature
	}
	return nil
}

func validateKind(k Kind) error {
	switch k {
	case KindMachine, KindApp, KindAgent:
		return nil
	default:
		return fmt.Errorf("%w: %q", ErrUnknownKind, k)
	}
}
