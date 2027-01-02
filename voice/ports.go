package voice

import (
	"context"
	"encoding/binary"
	"fmt"
	"log"
	"math"
	"os"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/view"
	"github.com/atakang7/axon/v2/voice/audio"
)

// What every system shares: the wiring of the controller and the cue sounds.
// Each system adds startRecording, openPlayer, playCue, talkKeyHeld and runVoice.

func voicePortsFor(j *voiceHub) voicePorts {
	return voicePorts{
		startRec: func() (voiceRec, error) {
			r, err := startRecording()
			if err != nil {
				return nil, err
			}
			return r, nil
		},
		warm: func() {
			go j.agent.tell(view.MethodWarm, struct{}{})
			warmHTTP()
		},
		stt: func(ctx context.Context, wav []byte) (string, error) {
			_, spool := j.mouth(openPlayer)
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
			_, spool := j.mouth(openPlayer)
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
			log.Printf("axon voice: %s", s)
			hudShow(hudOf(s), 0)
			reportVoiceState(s)
		},
		keyHeld:    talkKeyHeld,
		saveFailed: saveFailed,
	}
}

// voiceState is what the other windows see of Voice.
func voiceState(s vstate) home.Status {
	host, _ := os.Hostname()
	if host == "" {
		host = "local"
	}
	now := time.Now().UTC()
	st := home.Status{
		AgentID: fmt.Sprintf("%s:voice:%d", host, os.Getpid()),
		Machine: host, AgentName: "voice", App: "voice", PID: os.Getpid(),
		State: "idle", At: now,
	}
	step := map[vstate]string{vRecording: "listen", vTranscribing: "transcribe", vRouting: "think", vGenerating: "speak", vPlaying: "speak"}[s]
	switch {
	case step != "":
		st.State, st.Step, st.StepStartedAt = "working", step, now
	case s == vPaused:
		st.Step = "paused"
	case s == vError:
		st.State, st.Reason = "failed", "voice error"
	}
	return st
}

// reportVoiceState tells the daemon without holding up sound or screen.
func reportVoiceState(s vstate) {
	st := voiceState(s)
	go func() {
		h, err := axonHome()
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()
		_ = h.Report(ctx, st)
	}()
}

// runVoiceFile sends one recorded clip through the whole flow and waits
// until Axon Voice is idle again.
func runVoiceFile(j *voiceHub, wav []byte) error {
	c := newVoiceCtl(voicePortsFor(j))
	j.ctl = c
	go c.run()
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
