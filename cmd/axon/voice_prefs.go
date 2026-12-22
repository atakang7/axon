package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/atakang7/axon/v2/internal/stream"
)

// known is what Axon knows: one stream for the voice, the phone and
// everything else on this computer, and the same one on the user's others.
func known() *stream.Stream { return stream.Open(filepath.Join(filepath.Dir(voiceDir()), "stream")) }

// voicePrefs is how the user wants Axon to be. It is said once, to any of
// their machines.
type voicePrefs struct {
	NotificationsMuted bool   `json:"notifications_muted"`
	Style              string `json:"style"`
}

const (
	quietKey = "prefs/quiet"
	styleKey = "prefs/style"
)

func loadVoicePrefs() (p voicePrefs) {
	k := known()
	if !k.Get(quietKey, &p.NotificationsMuted) {
		importPrefs(k)
		k.Get(quietKey, &p.NotificationsMuted)
	}
	k.Get(styleKey, &p.Style)
	return p
}

func saveVoicePrefs(p voicePrefs) {
	_ = known().Say(quietKey, p.NotificationsMuted)
	_ = known().Say(styleKey, p.Style)
}

// quiet is true when the user wants to hear only what they asked to be told.
func quiet() bool { return loadVoicePrefs().NotificationsMuted }

// importPrefs brings in the file an Axon before the stream kept.
func importPrefs(k *stream.Stream) {
	file := filepath.Join(voiceDir(), "prefs.json")
	info, err := os.Stat(file)
	if err != nil {
		return
	}
	var p voicePrefs
	data, err := os.ReadFile(file)
	if err != nil || json.Unmarshal(data, &p) != nil {
		return
	}
	at := info.ModTime().UTC()
	muted, _ := json.Marshal(p.NotificationsMuted)
	style, _ := json.Marshal(p.Style)
	_ = k.Bring(stream.Signal{Key: quietKey, At: at, Value: muted}, stream.Signal{Key: styleKey, At: at, Value: style})
}
