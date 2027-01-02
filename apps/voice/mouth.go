package voice

import (
	"context"
	"log"

	"github.com/atakang7/axon/apps/voice/audio"
)

// pcmPlayerBridge lends voicePlayer to audio.PCMPlayer.
type pcmPlayerBridge struct{ vp voicePlayer }

func (b pcmPlayerBridge) Write(pcm []byte)      { b.vp.write(pcm) }
func (b pcmPlayerBridge) End()                  { b.vp.end() }
func (b pcmPlayerBridge) Pause()                { b.vp.pause() }
func (b pcmPlayerBridge) Resume()               { b.vp.resume() }
func (b pcmPlayerBridge) Stop()                 { b.vp.stop() }
func (b pcmPlayerBridge) Level() float64        { return b.vp.level() }
func (b pcmPlayerBridge) Done() <-chan struct{} { return b.vp.done() }

// mouth is what turns words into sound, and the spool that keeps a recording
// until it got through. Both are made at the first need.
func (j *voiceHub) mouth(newPl func(rate int) (voicePlayer, error)) (*audio.SentenceTTSPipeline, *audio.WALSpool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.spool == nil {
		j.spool = audio.NewWALSpool(folder())
	}
	if j.ttsPipe == nil {
		j.ttsPipe = audio.NewSentenceTTSPipeline(audio.PipelineConfig{
			SampleRate: voiceSpeakRate,
			PlayLead:   playLead,
			Prefetch:   2,
			CacheSize:  64,
			CacheSalt:  voiceSpeakModel + ":" + voiceIDRef(),
			Synth: func(ctx context.Context, clause string, onPCM func([]byte)) error {
				return speakStream(ctx, j.key, clause, onPCM)
			},
			NewPlayer: func(rate int) (audio.PCMPlayer, error) {
				vp, err := newPl(rate)
				if err != nil {
					return nil, err
				}
				return pcmPlayerBridge{vp: vp}, nil
			},
		})
	}
	return j.ttsPipe, j.spool
}

// runStreamingTurn sends what was said to the agent and speaks the answer while
// it still comes: the first clause plays while the second is being written.
func (j *voiceHub) runStreamingTurn(
	ctx context.Context,
	said string,
	newPl func(rate int) (voicePlayer, error),
	onPlayerStart func(voicePlayer),
) ([]byte, error) {
	pipe, _ := j.mouth(newPl)
	sess := pipe.StartStream(ctx, func(pl audio.PCMPlayer) {
		if b, ok := pl.(pcmPlayerBridge); ok && onPlayerStart != nil {
			onPlayerStart(b.vp)
		}
	})
	defer context.AfterFunc(ctx, sess.Abort)()
	err := j.agent.ask(ctx, said, sess.PushToken, func(tool string) {
		log.Printf("axon voice: tool -> %s", tool)
		hudShow(hudWork, 0)
	})
	if err != nil {
		sess.Abort()
		saveFailedTranscript(said, err)
		return nil, err
	}
	return sess.CloseInput()
}
