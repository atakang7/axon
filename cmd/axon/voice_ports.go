package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"net/http"
	"time"

	"github.com/atakang7/axon/v2/internal/audio"
)

// What every system shares: the wiring of the controller and the cue sounds.
// Each system adds startRecording, openPlayer, playCue, talkKeyHeld and runVoice.

func voicePortsFor(j *voiceHub) voicePorts {
	return voicePorts{
		startRec: func() (voiceRec, error) {
			j.glance()
			r, err := startRecording()
			if err != nil {
				return nil, err
			}
			return r, nil
		},
		warm: warmHTTP,
		stt: func(ctx context.Context, wav []byte) (string, error) {
			_, _, spool := j.ensureBrain(openPlayer)
			walID := spool.Begin(wav)
			txt, err := transcribe(ctx, j.key, wav)
			if err != nil {
				spool.Fail(walID, err)
				return "", err
			}
			spool.SaveTranscript(walID, txt)
			return txt, nil
		},
		streamTurn: func(ctx context.Context, said string, onPlayer func(voicePlayer)) ([]byte, error) {
			_, _, spool := j.ensureBrain(openPlayer)
			pcm, err := j.runStreamingTurn(ctx, said, openPlayer, onPlayer)
			if err != nil {
				spool.Fail("", err)
				return pcm, err
			}
			spool.Commit("")
			return pcm, nil
		},
		tts: func(ctx context.Context, text string, out func([]byte)) error {
			return speakStream(ctx, j.key, text, out)
		},
		newPlayer: openPlayer,
		sound:     playCue,
		show: func(s vstate) {
			fmt.Println(time.Now().Format("15:04:05.000"), s)
			hudShow(hudOf(s), 0)
		},
		keyHeld:    talkKeyHeld,
		saveFailed: saveFailed,
		keep: func(said []heldWord) error {
			_, err := heldThere(context.Background(), http.MethodPost, said)
			return err
		},
		held: func(ctx context.Context) []heldWord {
			said, err := heldThere(ctx, http.MethodDelete, nil)
			if err != nil || len(said) == 0 {
				return nil
			}
			hear := func(ctx context.Context, sound []byte) (string, error) { return transcribe(ctx, j.key, sound) }
			if hearAll(ctx, said, hear) != nil {
				_, _ = heldThere(context.WithoutCancel(ctx), http.MethodPost, said)
				return nil
			}
			return said
		},
		plain: audio.PlainVoice,
	}
}

// runVoiceFile sends one recorded clip through the whole flow and waits
// until Axon Voice is idle again.
func runVoiceFile(j *voiceHub, wav []byte) error {
	c := newVoiceCtl(voicePortsFor(j))
	j.ctl = c
	go c.run()
	go keepBenching(j)
	c.post(vevent{kind: evFile, pcm: wav})
	busy := false
	for quiet := 0; quiet < 15; time.Sleep(20 * time.Millisecond) {
		if s := c.get(); s == vIdle || s == vError {
			if busy {
				quiet++
			}
		} else {
			busy, quiet = true, 0
		}
	}
	c.post(vevent{kind: evQuit})
	return nil
}

// Short local cues, built once, never part of a recording.
var cues = [4][]byte{
	sndStart: cue(60, 0.22, 880, 1320),
	sndEnd:   cue(60, 0.22, 1320, 880),
	sndOK:    cue(100, 0.2, 990, 1480),
	sndErr:   cue(150, 0.25, 300, 200),
}

// cue is a soft sine sweep from f0 to f1 Hz with faded edges, as a WAV.
func cue(ms int, gain, f0, f1 float64) []byte {
	const rate = 44100
	n := rate * ms / 1000
	pcm := make([]byte, 2*n)
	ph := 0.0
	for i := 0; i < n; i++ {
		t := float64(i) / float64(n)
		ph += 2 * math.Pi * (f0 + (f1-f0)*t) / rate
		env := math.Min(1, math.Min(t*12, (1-t)*6))
		binary.LittleEndian.PutUint16(pcm[2*i:], uint16(int16(math.Sin(ph)*env*gain*32767)))
	}
	return audio.WAVBytes(pcm, rate)
}

// keepBenching measures the providers now and every six hours.
func keepBenching(j *voiceHub) {
	for {
		benchProviders(context.Background(), j.key)
		time.Sleep(benchEvery)
	}
}
