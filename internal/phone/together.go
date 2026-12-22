package phone

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"time"
)

// Take is the connection to the user's chat, for their other machines: one of
// them answers there while this one is off.
func (p *Phone) Take() (json.RawMessage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	pair, err := p.ownLocked()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(pair)
}

// ownLocked reads the pairing. One made by `axon env phone`, or before there
// was more than one machine, belongs to this one.
func (p *Phone) ownLocked() (Pairing, error) {
	pair, err := load(p.File)
	if err != nil || p.Name == "" || pair.Chat == "" || pair.Home != "" {
		return pair, err
	}
	pair.Home = p.Name
	if pair.At.IsZero() {
		pair.At = time.Now().UTC().Round(0)
	}
	return pair, store(p.File, pair)
}

// Merge takes over a newer connection, or a disconnection, and what was
// handled in the chat meanwhile.
func (p *Phone) Merge(_ string, theirs json.RawMessage) error {
	var o Pairing
	if err := json.Unmarshal(theirs, &o); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	mine, err := p.ownLocked()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if o.At.After(mine.At) {
		return store(p.File, o)
	}
	if !o.At.Equal(mine.At) || o.Token != mine.Token || o.Chat != mine.Chat {
		return nil
	}
	sent := map[string]result{}
	maps.Copy(sent, mine.Sent)
	for id, r := range o.Sent {
		if was, ok := sent[id]; !ok || r.At > was.At {
			sent[id] = r
		}
	}
	forget(sent)
	if o.After <= mine.After && maps.Equal(sent, mine.Sent) {
		return nil
	}
	mine.After, mine.Sent = max(mine.After, o.After), sent
	if p.pair.Token == mine.Token && p.pair.Chat == mine.Chat {
		p.pair = mine
	}
	return store(p.File, mine)
}

// Disconnect ends the connection on this machine, and as they hear of it on
// all others.
func Disconnect(file string) error {
	pair, err := load(file)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && pair.Chat == "") {
		return nil
	}
	return store(file, Pairing{At: time.Now().UTC().Round(0)})
}

// Serving reports whether this machine answers the chat now.
func (p *Phone) Serving() bool { return p.serving.Load() }
