// Package push calls the user's phone while Axon's page on it is closed. The
// message goes through the push service of the phone's browser, which only
// passes it on: just the phone can read it (RFC 8291, 8188 and 8292).
package push

import (
	"bytes"
	"cmp"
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
	// Caller is the same page on the machine that calls, for when the one the
	// phone knows is off.
	Caller string `json:"caller,omitempty"`
}

// Devices are the phones to call, kept in a file with the key they know this
// computer by.
type Devices struct {
	File   string
	Self   string       // this machine's name
	Client *http.Client // nil for the default one

	mu sync.Mutex
}

type kept struct {
	Key     string  `json:"key"`
	Devices []known `json:"devices"`
}

// known is a phone with all another machine needs to call it too.
type known struct {
	Device
	Key  string    `json:"key"`  // of the machine it was added on
	Home string    `json:"home"` // that machine
	At   time.Time `json:"at"`   // of the last change
	Gone bool      `json:"gone,omitempty"`
}

const keepDevices = 10

var (
	b64   = base64.RawURLEncoding
	pause = 5 * time.Second // after a failed call, doubled each time
	tries = 8

	errGone = errors.New("the phone no longer takes messages")
)

func (d *Devices) load() (k kept, err error) {
	raw, err := atomicfile.Read(d.File)
	if errors.Is(err, fs.ErrNotExist) {
		return k, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &k)
	}
	return k, err
}

// loadKey also makes this machine's key when there is none yet.
func (d *Devices) loadKey() (kept, *ecdsa.PrivateKey, error) {
	k, err := d.load()
	if err != nil {
		return k, nil, err
	}
	if k.Key != "" {
		priv, err := parse(k.Key)
		return k, priv, err
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return k, nil, err
	}
	raw, err := priv.Bytes()
	if err != nil {
		return k, nil, err
	}
	k.Key = b64.EncodeToString(raw)
	return k, priv, d.save(k)
}

func parse(key string) (*ecdsa.PrivateKey, error) {
	raw, err := b64.DecodeString(key)
	if err != nil {
		return nil, err
	}
	return ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
}

func (d *Devices) save(k kept) error {
	raw, err := json.Marshal(k)
	if err != nil {
		return err
	}
	return atomicfile.Write(d.File, raw, 0o600)
}

// Key is what a phone's browser needs to take messages from this computer.
func (d *Devices) Key() (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, priv, err := d.loadKey()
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
	d.mu.Lock()
	defer d.mu.Unlock()
	k, _, err := d.loadKey()
	if err != nil {
		return err
	}
	now := known{Device: dev, Key: k.Key, Home: d.Self, At: time.Now().UTC().Round(0)}
	for _, was := range k.Devices {
		if same := was; !was.Gone {
			if same.At = now.At; same == now {
				return nil
			}
		}
	}
	return d.put(k, now)
}

// put keeps the newest of what is known about each phone.
func (d *Devices) put(k kept, more ...known) error {
	was := slices.Clone(k.Devices)
	for _, n := range more {
		i := slices.IndexFunc(k.Devices, func(o known) bool { return o.Endpoint == n.Endpoint })
		switch {
		case i < 0:
			k.Devices = append(k.Devices, n)
		case newer(n, k.Devices[i]) > 0:
			k.Devices[i] = n
		}
	}
	slices.SortFunc(k.Devices, newer)
	if n := len(k.Devices) - keepDevices; n > 0 {
		k.Devices = slices.Delete(k.Devices, 0, n)
	}
	if slices.Equal(was, k.Devices) {
		return nil
	}
	return d.save(k)
}

func newer(a, b known) int {
	return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.Endpoint, b.Endpoint), cmp.Compare(a.Key, b.Key))
}

func (d *Devices) drop(dev known) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if k, err := d.load(); err == nil {
		dev.Gone, dev.At = true, time.Now().UTC().Round(0)
		_ = d.put(k, dev)
	}
}

// Take is what the user's other machines need to call the phones too.
func (d *Devices) Take() (json.RawMessage, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	k, err := d.load()
	if err != nil || len(k.Devices) == 0 {
		return nil, err
	}
	return json.Marshal(k.Devices)
}

// Merge adds the phones another machine knows.
func (d *Devices) Merge(_ string, theirs json.RawMessage) error {
	var more []known
	if err := json.Unmarshal(theirs, &more); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	k, err := d.load()
	if err != nil {
		return err
	}
	return d.put(k, more...)
}

// Home is the machine that calls the phones while it is on: the one the last
// phone was added on. There is none without a phone to call.
func (d *Devices) Home() (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	k, _ := d.load()
	for _, dev := range slices.Backward(k.Devices) {
		if !dev.Gone {
			return dev.Home, true
		}
	}
	return "", false
}

// Send calls every phone, and tries again for a few minutes when the line is
// down. It reports whether at least one took the message.
func (d *Devices) Send(ctx context.Context, m Message) bool {
	d.mu.Lock()
	k, err := d.load()
	d.mu.Unlock()
	if err != nil {
		return false
	}
	if r := []rune(m.Body); len(r) > 600 {
		m.Body = string(r[:599]) + "…"
	}
	text, err := json.Marshal(m)
	if err != nil {
		return false
	}
	var wg sync.WaitGroup
	took := make([]bool, len(k.Devices))
	for i, dev := range k.Devices {
		priv, err := parse(dev.Key)
		if dev.Gone || err != nil {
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
					d.drop(dev)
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
