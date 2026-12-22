package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// voicePrefs is how the user wants Axon to be. It is said once, to any of
// their machines, and the newest word holds on all of them.
type voicePrefs struct {
	NotificationsMuted bool      `json:"notifications_muted,omitempty"`
	Style              string    `json:"style,omitempty"`
	At                 time.Time `json:"at,omitzero"` // when they said so
}

func loadVoicePrefs() voicePrefs {
	var p voicePrefs
	if data, err := os.ReadFile(filepath.Join(voiceDir(), "prefs.json")); err == nil {
		_ = json.Unmarshal(data, &p)
	}
	return p
}

func saveVoicePrefs(p voicePrefs) {
	p.At = time.Now().UTC()
	if was := loadVoicePrefs().At; !p.At.After(was) { // the clock went back
		p.At = was.Add(time.Millisecond)
	}
	_ = storeVoicePrefs(p)
}

func storeVoicePrefs(p voicePrefs) error {
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	_ = os.MkdirAll(voiceDir(), 0o700) // the phone may ask for quiet before the voice ever ran
	return atomicfile.Write(filepath.Join(voiceDir(), "prefs.json"), data, 0o600)
}

// quiet is true when the user wants to hear only what they asked to be told.
func quiet() bool { return loadVoicePrefs().NotificationsMuted }

// sharedPrefs is the part the user's machines have in common.
type sharedPrefs struct{ mu sync.Mutex }

func (*sharedPrefs) Take() (json.RawMessage, error) { return json.Marshal(loadVoicePrefs()) }

func (s *sharedPrefs) Merge(_ string, theirs json.RawMessage) error {
	var o voicePrefs
	if err := json.Unmarshal(theirs, &o); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !o.At.After(loadVoicePrefs().At) {
		return nil
	}
	return storeVoicePrefs(o)
}
