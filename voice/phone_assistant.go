package voice

import (
	"context"
	"time"
)

// PhoneAssistant is the narrow surface the env daemon's phone bridge uses to
// share voice memory, brain turns, speech transcription, and desktop presence.
type PhoneAssistant struct {
	hub *voiceHub
}

// NewPhoneAssistant returns a phone-side handle backed by this machine's voice
// memory and OpenRouter credentials.
func NewPhoneAssistant() *PhoneAssistant {
	return &PhoneAssistant{hub: &voiceHub{key: openRouterKey()}}
}

// HasKey reports whether an OpenRouter API key is configured.
func (a *PhoneAssistant) HasKey() bool { return a.hub.key != "" }

// Record appends a spoken/sent line to companion memory.
func (a *PhoneAssistant) Record(line string) {
	a.hub.memory().Record(time.Now(), "Axon Voice", line)
}

// Ask sends a text message through the voice brain and returns the spoken reply.
func (a *PhoneAssistant) Ask(ctx context.Context, text string) (string, error) {
	b, _, _ := a.hub.ensureBrain(nil)
	res, err := b.HandleStream(ctx, text, func(string) {}, func(string) {})
	return res.Spoken, err
}

// Hear transcribes an OGG voice clip from Telegram.
func (a *PhoneAssistant) Hear(ctx context.Context, ogg []byte) (string, error) {
	return transcribeFile(ctx, a.hub.key, "clip.ogg", ogg)
}

// UserPresent reports whether the user appears active at this computer.
func (a *PhoneAssistant) UserPresent() bool { return userDesktop{}.Present() }
