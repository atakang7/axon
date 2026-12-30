// Package audio implements Axon Voice's hardware-agnostic streaming audio
// backend: write-ahead recording/transcript spooling (zero-lost-voice),
// vocal-tag-aware incremental clause splitting, concurrent sentence-pipelined
// TTS prefetching into a single gapless PCM player, LRU phrase caching, and
// PCM signal conditioning.
//
// It deliberately imports zero LLM, tool, or OS-specific packages.
package audio

import "context"

// Synthesizer streams 16-bit little-endian mono PCM chunks for a single spoken
// clause into onPCM.
type Synthesizer func(ctx context.Context, clause string, onPCM func([]byte)) error

// PCMPlayer is the narrow speaker output port implemented by OS audio drivers
// (WinMM waveOut on Windows, fakes in tests).
type PCMPlayer interface {
	Write(pcm []byte)
	End()
	Pause()
	Resume()
	Stop()
	Level() float64
	Done() <-chan struct{}
}

// PlayerFactory opens a new streaming PCMPlayer at sampleRate Hz.
type PlayerFactory func(sampleRate int) (PCMPlayer, error)
