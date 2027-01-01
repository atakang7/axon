package policy

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// DefaultPassTTL is how long a short-lived pass stays valid (10 minutes).
const DefaultPassTTL = 10 * time.Minute

var (
	ErrInvalidPass = errors.New("policy: invalid pass signature")
	ErrExpiredPass = errors.New("policy: pass expired")
	ErrPassScope   = errors.New("policy: pass does not match actor, job, machine, or capability")
)

// Pass is a short-lived signed note saying who may do what, on which machine,
// for which single job, until ExpiresAt.
type Pass struct {
	Actor      string    `json:"actor"`
	JobID      string    `json:"job_id"`
	Machine    string    `json:"machine"`
	Capability string    `json:"capability"`
	ExpiresAt  time.Time `json:"expires_at"`
	Signature  string    `json:"signature"`
}

func (p Pass) canonicalBytes() ([]byte, error) {
	cp := p
	cp.Signature = ""
	cp.ExpiresAt = cp.ExpiresAt.UTC().Truncate(time.Second)
	return json.Marshal(cp)
}

// IssuePass signs a new short-lived Pass with the machine's Ed25519 key.
func IssuePass(priv ed25519.PrivateKey, actor, jobID, machine, capability string, expiresAt time.Time) (Pass, error) {
	p := Pass{
		Actor:      actor,
		JobID:      jobID,
		Machine:    machine,
		Capability: strings.ToLower(strings.TrimSpace(capability)),
		ExpiresAt:  expiresAt.UTC().Truncate(time.Second),
	}
	payload, err := p.canonicalBytes()
	if err != nil {
		return Pass{}, err
	}
	p.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(priv, payload))
	return p, nil
}

// VerifyPass checks signature, expiry, and exact actor/job/machine/capability match.
func VerifyPass(pub ed25519.PublicKey, p Pass, actor, jobID, machine, capability string, now time.Time) error {
	if len(pub) != ed25519.PublicKeySize || p.Signature == "" {
		return ErrInvalidPass
	}
	sig, err := base64.StdEncoding.DecodeString(p.Signature)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ErrInvalidPass
	}
	payload, err := p.canonicalBytes()
	if err != nil {
		return ErrInvalidPass
	}
	if !ed25519.Verify(pub, payload, sig) {
		return ErrInvalidPass
	}
	if now.UTC().After(p.ExpiresAt.UTC()) {
		return ErrExpiredPass
	}
	if p.Actor != actor || p.JobID != jobID || !strings.EqualFold(p.Machine, machine) ||
		!strings.EqualFold(p.Capability, strings.TrimSpace(capability)) {
		return ErrPassScope
	}
	return nil
}
