package host

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/datadir"
	axon "github.com/atakang7/axon/v2/runtime"
)

// Axon Voice inbox: every axon UI bridge announces itself in datadir.Voice() as
// <pid>.json (folder, topic) and takes requests that `axon voice` drops as
// <pid>.in.json, between turns. The answer is written to the request's Reply
// path so axon voice can speak it.

// VoicePresence is one live coding-agent instance's heartbeat file in datadir.Voice().
type VoicePresence struct {
	PID   int    `json:"pid"`
	Cwd   string `json:"cwd"`
	Topic string `json:"topic"`
	Busy  bool   `json:"busy"`
}

// VoiceRequest is an instruction dropped by Axon Voice into a coding agent's inbox.
type VoiceRequest struct {
	Text  string `json:"text"`
	Reply string `json:"reply"`
}

// InboxPath returns the path for a process-scoped file under datadir.Voice().
func InboxPath(pid int, suffix string) string {
	return filepath.Join(datadir.Voice(), strconv.Itoa(pid)+suffix)
}

// WatchVoice keeps this process's presence current and sends each
// request it finds to out while idle holds. It stops when ctx ends and
// removes its files.
func WatchVoice(ctx context.Context, presence func() VoicePresence, out chan<- VoiceRequest) {
	_ = os.MkdirAll(datadir.Voice(), 0o700)
	pid := os.Getpid()
	me, in := InboxPath(pid, ".json"), InboxPath(pid, ".in.json")
	defer os.Remove(me)
	defer os.Remove(in)
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	var last []byte
	for {
		p := presence()
		if data, _ := json.Marshal(p); string(data) != string(last) {
			if atomicfile.Write(me, data, 0o600) == nil {
				last = data
			}
		}
		if data, err := os.ReadFile(in); err == nil && os.Remove(in) == nil { // a file still held is read next time
			var r VoiceRequest
			if json.Unmarshal(data, &r) == nil && r.Text != "" {
				select {
				case out <- r:
				case <-ctx.Done():
					return
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// PresenceOf is how this process announces agent to axon voice.
func PresenceOf(agent *axon.Agent, busy func() bool) func() VoicePresence {
	return func() VoicePresence {
		cwd, _ := os.Getwd()
		return VoicePresence{
			PID:   os.Getpid(),
			Cwd:   cwd,
			Topic: sessionTopic(agent.SessionPath(), cwd),
			Busy:  busy(),
		}
	}
}

// AnswerVoice leaves a turn's outcome where axon voice waits for it. A request
// that wants no spoken answer has no reply path.
func AnswerVoice(replyPath string, res axon.StepResult, err error) {
	if replyPath == "" {
		return
	}
	text := res.Assistant
	if err != nil {
		text = err.Error()
	}
	_ = atomicfile.Write(replyPath, []byte(text), 0o600)
}
