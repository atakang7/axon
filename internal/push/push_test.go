package push

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

func phone(endpoint string) (d Device) {
	d.Endpoint = endpoint
	d.Keys.P256dh = "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"
	d.Keys.Auth = "BTBZMqHH6r4Tts7J_aSIgg"
	return d
}

// The example of RFC 8291, section 5.
func TestAPhoneCanReadIt(t *testing.T) {
	raw, _ := b64.DecodeString("yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw")
	salt, _ := b64.DecodeString("DGv6ra1nlYgDCS1FRnbzlw")
	once, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	got, err := sealWith(phone(""), []byte("When I grow up, I want to be a watermelon"), once, salt)
	if err != nil {
		t.Fatal(err)
	}
	const want = "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27mlmlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPTpK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if b64.EncodeToString(got) != want {
		t.Errorf("got %s", b64.EncodeToString(got))
	}
}

func TestPhonesAreCalledUntilTheyAreGone(t *testing.T) {
	was := pause
	pause = time.Millisecond
	t.Cleanup(func() { pause = was })
	var calls atomic.Int32
	var auth atomic.Value
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch {
		case r.URL.Path == "/gone":
			w.WriteHeader(http.StatusGone)
		case calls.Add(1) == 1:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			auth.Store(r.Header.Get("Authorization"))
			w.WriteHeader(http.StatusCreated)
		}
	}))
	defer srv.Close()
	d := &Devices{File: filepath.Join(t.TempDir(), "push.json"), Known: stream.New(), Client: srv.Client()}
	if _, any := d.Home(); any {
		t.Error("a phone nobody added")
	}
	key, err := d.Key()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/here", "/gone", "/here"} {
		if err := d.Add(phone(srv.URL + p)); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Add(phone("http://10.0.0.1/x")); err == nil {
		t.Error("took an address that is no push service")
	}
	if !d.Send(context.Background(), Message{Title: "Axon", Body: strings.Repeat("long ", 2000)}) || calls.Load() != 2 {
		t.Errorf("not told after a hiccup: %d calls", calls.Load())
	}
	if k := d.Known.All(callKey); len(k) != 1 || k[0].Key != callKey+srv.URL+"/here" {
		t.Errorf("kept %+v", k)
	}
	if again, _ := d.Key(); again != key {
		t.Error("the key changed, so every phone would have to be added again")
	}

	// The service checks this signature against the key the phone was given.
	head, _ := auth.Load().(string)
	token, k, _ := strings.Cut(strings.TrimPrefix(head, "vapid t="), ", k=")
	part := strings.Split(token, ".")
	if len(part) != 3 || k != key {
		t.Fatalf("%q", head)
	}
	raw, _ := b64.DecodeString(key)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), raw)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := b64.DecodeString(part[2])
	sum := sha256.Sum256([]byte(part[0] + "." + part[1]))
	if len(sig) != 64 || !ecdsa.Verify(pub, sum[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Error("the signature does not fit")
	}
	var c struct{ Aud string }
	body, _ := b64.DecodeString(part[1])
	if json.Unmarshal(body, &c) != nil || c.Aud != srv.URL {
		t.Errorf("signed for %q", c.Aud)
	}
}

func TestAnotherComputerCanCallThePhoneToo(t *testing.T) {
	var from atomic.Value
	srv := httptest.NewTLSServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { from.Store(r.Header.Get("Authorization")) }))
	defer srv.Close()
	on := func(name string) *Devices {
		return &Devices{Self: name, File: filepath.Join(t.TempDir(), "push.json"), Known: stream.New(), Client: srv.Client()}
	}
	give := func(a, b *Devices) {
		t.Helper()
		raw, err := a.Known.Take()
		if err != nil {
			t.Fatal(err)
		}
		if raw != nil && b.Known.Merge(a.Self, raw) != nil {
			t.Fatal("not taken")
		}
	}
	pc, laptop := on("pc"), on("laptop")
	give(laptop, pc) // nothing yet
	if err := pc.Add(phone(srv.URL + "/a")); err != nil {
		t.Fatal(err)
	}
	give(pc, laptop)
	if home, any := laptop.Home(); home != "pc" || !any {
		t.Errorf("home %q", home)
	}
	key, _ := pc.Key()
	if !laptop.Send(t.Context(), Message{Body: "x"}) || !strings.HasSuffix(from.Load().(string), "k="+key) {
		t.Errorf("the phone takes messages only from the key it knows, not %v", from.Load())
	}

	// Gone on one is gone on both, whoever speaks last.
	_ = laptop.Known.Forget(callKey+srv.URL+"/a", time.Time{})
	give(pc, laptop)
	give(laptop, pc)
	for _, d := range []*Devices{pc, laptop} {
		if _, any := d.Home(); any {
			t.Errorf("%s still calls it", d.Self)
		}
	}
	// It can come back, to another machine.
	if err := laptop.Add(phone(srv.URL + "/a")); err != nil {
		t.Fatal(err)
	}
	give(laptop, pc)
	if home, _ := pc.Home(); home != "laptop" {
		t.Errorf("home %q", home)
	}
}
