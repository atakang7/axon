package phone

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/atakang7/axon/v2/internal/atomicfile"
	"os"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

// chatKey is where Axon knows the user's chat from. It is one chat for all
// their machines: one of them answers there while another is off.
const chatKey = "phone/chat"

// on begins the keys of what happened in this chat. Another chat counts its
// events and messages anew.
func (c Pairing) on(what string) string {
	sum := sha256.Sum256([]byte(c.Token + "\n" + string(c.Chat)))
	return "phone/" + hex.EncodeToString(sum[:6]) + "/" + what
}

// paired is the user's chat now, or one without a Chat. One that belongs to no
// machine yet, as `axon env phone` makes it, becomes this one's.
func (p *Phone) paired() (Pairing, error) {
	if err := p.Known.Err(); err != nil {
		return Pairing{}, err
	}
	var c Pairing
	n, ok := p.Known.Signal(chatKey)
	if !ok {
		return c, nil
	}
	if err := n.Read(&c); err != nil {
		return Pairing{}, err
	}
	if c.Home == "" && p.Name != "" {
		c.Home = p.Name
		raw, err := json.Marshal(c)
		if err != nil {
			return c, err
		}
		n.At, n.Value = n.At.Add(time.Millisecond), raw // still older than any other chat was
		return c, p.Known.Bring(n)
	}
	return c, nil
}

// after is the mark of the last event any machine handled. Each has its own,
// so that two that were apart never go back.
func (p *Phone) after(c Pairing) (last int64) {
	for _, n := range p.Known.All(c.on("after/")) {
		var at int64
		if n.Read(&at) == nil {
			last = max(last, at)
		}
	}
	return last
}

func (p *Phone) handled(c Pairing, mark int64) { _ = p.Known.Say(c.on("after/"+p.Name), mark) }

// Disconnect ends the connection on all of the user's machines.
func Disconnect(known *stream.Stream) error { return known.Forget(chatKey, time.Time{}) }

// Connected reports whether a phone is connected.
func Connected(known *stream.Stream) bool {
	_, ok := known.Signal(chatKey)
	return ok
}

// Serving reports whether this machine answers the chat now.
func (p *Phone) Serving() bool { return p.serving.Load() }

// Bring moves the pairing of an older Axon from its file into known.
func Bring(known *stream.Stream, file string) {
	info, err := os.Stat(file)
	if err != nil {
		return
	}
	data, err := atomicfile.Read(file)
	var old struct {
		Pairing
		After int64             `json:"after"`
		Sent  map[string]result `json:"sent"`
	}
	if err != nil || json.Unmarshal(data, &old) != nil {
		return
	}
	if old.Chat != "" {
		at := info.ModTime().UTC()
		var all []stream.Signal
		bring := func(key string, v any, until time.Time) {
			raw, _ := json.Marshal(v)
			all = append(all, stream.Signal{Key: key, At: at, Until: until, Value: raw})
		}
		bring(chatKey, old.Pairing, time.Time{})
		bring(old.on("after/"), old.After, time.Time{})
		for id, r := range old.Sent {
			bring(old.on("sent/"+id), r, at.Add(keepSent))
		}
		if known.Bring(all...) != nil {
			return
		}
	}
	_ = os.Remove(file) // it holds a key
}
