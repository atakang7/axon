// Package push calls the user's phone while Axon's page on it is closed. The
// message goes through the push service of the phone's browser, which only
// passes it on: just the phone can read it (RFC 8291, 8188 and 8292).
package push

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/stream"
)

// Device is one phone's browser, as it describes itself.
type Device struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// Message is what the phone shows.
type Message struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	Open  string `json:"open,omitempty"` // the page a tap opens
	// Silent shows it without a sound.
	Silent bool `json:"silent,omitempty"`
	// Caller is the same page on the machine that calls, for when the one the
	// phone knows is off.
	Caller string `json:"caller,omitempty"`
}

// Devices are the phones to call. File keeps the key they know this computer
// by, and Known the phones, for all of the user's machines.
type Devices struct {
	File   string
	Known  *stream.Stream
	Self   string       // this machine's name
	Client *http.Client // nil for the default one

	mu sync.Mutex
}

// known is a phone with all another machine needs to call it too.
type known struct {
	Device
	Key  string `json:"key"`  // of the machine it was added on
	Home string `json:"home"` // that machine
}

const callKey = "call/" // and the address the phone is called at

var (
	b64   = base64.RawURLEncoding
	pause = 5 * time.Second // after a failed call, doubled each time
	tries = 8

	errGone = errors.New("the phone no longer takes messages")
)

// key is this machine's own, made when there is none yet.
func (d *Devices) key() (string, *ecdsa.PrivateKey, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var k struct {
		Key string `json:"key"`
	}
	raw, err := atomicfile.Read(d.File)
	if err == nil {
		if err = json.Unmarshal(raw, &k); err != nil {
			return "", nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", nil, err
	}
	if k.Key != "" {
		priv, err := parse(k.Key)
		return k.Key, priv, err
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", nil, err
	}
	if raw, err = priv.Bytes(); err != nil {
		return "", nil, err
	}
	k.Key = b64.EncodeToString(raw)
	if raw, err = json.Marshal(k); err != nil {
		return "", nil, err
	}
	return k.Key, priv, atomicfile.Write(d.File, raw, 0o600)
}

func parse(key string) (*ecdsa.PrivateKey, error) {
	raw, err := b64.DecodeString(key)
	if err != nil {
		return nil, err
	}
	return ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
}

// Key is what a phone's browser needs to take messages from this computer.
func (d *Devices) Key() (string, error) {
	_, priv, err := d.key()
	if err != nil {
		return "", err
	}
	pub, err := priv.PublicKey.Bytes()
	return b64.EncodeToString(pub), err
}

// Add remembers a phone. One that is known already changes nothing.
func (d *Devices) Add(dev Device) error {
	u, err := url.Parse(dev.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("a push service is an https address")
	}
	if _, err := seal(dev, nil); err != nil {
		return err
	}
	key, _, err := d.key()
	if err != nil {
		return err
	}
	return d.Known.Say(callKey+dev.Endpoint, known{Device: dev, Key: key, Home: d.Self})
}

// Home is the machine that calls the phones while it is on: the one the last
// phone was added on. There is none without a phone to call.
func (d *Devices) Home() (home string, any bool) {
	var last time.Time
	for _, n := range d.Known.All(callKey) {
		var dev known
		if n.At.After(last) && n.Read(&dev) == nil {
			home, last, any = dev.Home, n.At, true
		}
	}
	return home, any
}

// Send calls every phone, and tries again for a few minutes when the line is
// down. It reports whether at least one took the message.
func (d *Devices) Send(ctx context.Context, m Message) bool {
	if r := []rune(m.Body); len(r) > 600 {
		m.Body = string(r[:599]) + "…"
	}
	text, err := json.Marshal(m)
	if err != nil {
		return false
	}
	var wg sync.WaitGroup
	phones := d.Known.All(callKey)
	took := make([]bool, len(phones))
	for i, sig := range phones {
		var dev known
		if sig.Read(&dev) != nil {
			continue
		}
		priv, err := parse(dev.Key)
		if err != nil {
			continue
		}
		wg.Go(func() {
			wait := pause
			for n := range tries {
				err := d.post(ctx, priv, dev.Device, text)
				if err == nil {
					took[i] = true
					return
				}
				if errors.Is(err, errGone) {
					_ = d.Known.Forget(sig.Key, time.Time{})
					return
				}
				if n == tries-1 {
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
					wait *= 2
				}
			}
		})
	}
	wg.Wait()
	return slices.Contains(took, true)
}

func (d *Devices) post(ctx context.Context, priv *ecdsa.PrivateKey, dev Device, text []byte) error {
	body, err := seal(dev, text)
	if err != nil {
		return errGone
	}
	who, err := vouch(priv, dev.Endpoint, time.Now())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, dev.Endpoint, bytes.NewReader(body))
	if err != nil {
		return errGone
	}
	req.Header.Set("Authorization", who)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", "86400") // a phone that is off gets it within a day
	req.Header.Set("Urgency", "high")
	c := d.Client
	if c == nil {
		c = http.DefaultClient
	}
	res, err := c.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	why, _ := io.ReadAll(io.LimitReader(res.Body, 300))
	switch {
	case res.StatusCode < 300:
		return nil
	case res.StatusCode == http.StatusNotFound, res.StatusCode == http.StatusGone:
		return errGone
	}
	return fmt.Errorf("push service: %s %s", res.Status, why)
}

// vouch signs who the message is from, so the service takes it from nobody else.
func vouch(priv *ecdsa.PrivateKey, endpoint string, now time.Time) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{"aud": u.Scheme + "://" + u.Host, "exp": now.Add(12 * time.Hour).Unix(), "sub": "https://github.com/atakang7/axon"})
	if err != nil {
		return "", err
	}
	token := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(token))
	r, s, err := ecdsa.Sign(rand.Reader, priv, sum[:])
	if err != nil {
		return "", err
	}
	pub, err := priv.PublicKey.Bytes()
	if err != nil {
		return "", err
	}
	return "vapid t=" + token + "." + b64.EncodeToString(append(pad(r), pad(s)...)) + ", k=" + b64.EncodeToString(pub), nil
}

func pad(n *big.Int) []byte { return n.FillBytes(make([]byte, 32)) }

// seal makes text readable for that phone only.
func seal(dev Device, text []byte) ([]byte, error) {
	once, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return sealWith(dev, text, once, salt)
}

func sealWith(dev Device, text []byte, once *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	theirs, err := b64.DecodeString(strings.TrimRight(dev.Keys.P256dh, "="))
	if err != nil {
		return nil, err
	}
	auth, err := b64.DecodeString(strings.TrimRight(dev.Keys.Auth, "="))
	if err != nil || len(auth) != 16 {
		return nil, errors.New("the phone sent no usable secret")
	}
	pub, err := ecdh.P256().NewPublicKey(theirs)
	if err != nil {
		return nil, err
	}
	shared, err := once.ECDH(pub)
	if err != nil {
		return nil, err
	}
	ours := once.PublicKey().Bytes()
	ikm, err := hkdf.Key(sha256.New, shared, auth, "WebPush: info\x00"+string(theirs)+string(ours), 32)
	if err != nil {
		return nil, err
	}
	key, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := binary.BigEndian.AppendUint32(slices.Clone(salt), 4096)
	out = append(append(out, byte(len(ours))), ours...)
	return gcm.Seal(out, nonce, append(slices.Clone(text), 2), nil), nil
}
