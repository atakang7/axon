package main

import (
	"os"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	axon "github.com/atakang7/axon/v2/runtime"
	"github.com/atakang7/axon/v2/voice"
)

// presenceOf is how this process announces agent to axon voice.
func presenceOf(agent *axon.Agent, busy func() bool) func() voice.Presence {
	return func() voice.Presence {
		cwd, _ := os.Getwd()
		return voice.Presence{
			PID:   os.Getpid(),
			Cwd:   cwd,
			Topic: sessionTopic(agent.SessionPath(), cwd),
			Busy:  busy(),
		}
	}
}

// answerVoice leaves a turn's outcome where axon voice waits for it. A request
// that wants no spoken answer has no reply path.
func answerVoice(replyPath string, res axon.StepResult, err error) {
	if replyPath == "" {
		return
	}
	text := res.Assistant
	if err != nil {
		text = err.Error()
	}
	_ = atomicfile.Write(replyPath, []byte(text), 0o600)
}
