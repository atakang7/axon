package main

import (
	"context"
	"fmt"
	"runtime/debug"
)

// broke turns a panic in what the voice was using into an error of the turn
// that used it, so one broken part never ends the voice. Use it with defer.
func broke(what string, err *error) {
	if r := recover(); r != nil {
		fmt.Printf("voice: %s broke: %v\n%s", what, r, debug.Stack())
		if err != nil {
			*err = fmt.Errorf("%s broke: %v", what, r)
		}
	}
}

// guarded is p with every call made safe by broke. What is optional and
// missing stays missing.
func (p voicePorts) guarded() voicePorts {
	q := p
	if p.startRec != nil {
		q.startRec = func() (r voiceRec, err error) {
			defer broke("the microphone", &err)
			return p.startRec()
		}
	}
	if p.warm != nil {
		q.warm = func() {
			defer broke("the connection", nil)
			p.warm()
		}
	}
	if p.stt != nil {
		q.stt = func(ctx context.Context, wav []byte) (text string, err error) {
			defer broke("the transcript", &err)
			return p.stt(ctx, wav)
		}
	}
	if p.streamTurn != nil {
		q.streamTurn = func(ctx context.Context, said string, onPlayer func(voicePlayer)) (pcm []byte, err error) {
			defer broke("the answer", &err)
			return p.streamTurn(ctx, said, onPlayer)
		}
	}
	if p.tts != nil {
		q.tts = func(ctx context.Context, text string, out func([]byte)) (err error) {
			defer broke("the speech", &err)
			return p.tts(ctx, text, out)
		}
	}
	if p.newPlayer != nil {
		q.newPlayer = func(rate int) (pl voicePlayer, err error) {
			defer broke("the speaker", &err)
			return p.newPlayer(rate)
		}
	}
	if p.muted != nil {
		q.muted = func() (is bool) {
			defer broke("the volume", nil)
			return p.muted()
		}
	}
	if p.sound != nil {
		q.sound = func(kind int) {
			defer broke("the cue", nil)
			p.sound(kind)
		}
	}
	if p.show != nil {
		q.show = func(s vstate) {
			defer broke("the overlay", nil)
			p.show(s)
		}
	}
	if p.keyHeld != nil {
		q.keyHeld = func() (is bool) {
			defer broke("the key", nil)
			return p.keyHeld()
		}
	}
	if p.saveFailed != nil {
		q.saveFailed = func(wav []byte) {
			defer broke("keeping the recording", nil)
			p.saveFailed(wav)
		}
	}
	if p.keep != nil {
		q.keep = func(said []heldWord) (err error) {
			defer broke("handing on", &err)
			return p.keep(said)
		}
	}
	if p.held != nil {
		q.held = func(ctx context.Context) (said []heldWord) {
			defer broke("what waits", nil)
			return p.held(ctx)
		}
	}
	if p.plain != nil {
		q.plain = func(ctx context.Context, text string) {
			defer broke("the computer's own voice", nil)
			p.plain(ctx, text)
		}
	}
	return q
}
