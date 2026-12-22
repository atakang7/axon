package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"

	axon "github.com/atakang7/axon/v2"
)

// Axon Voice inbox: every axon UI bridge announces itself in voiceDir() as
// <pid>.json (folder, topic) and takes requests that `axon voice` drops as
// <pid>.in.json. One that comes during a turn waits for it to end.

type voicePresence struct {
	PID   int    `json:"pid"`
	Cwd   string `json:"cwd"`
	Topic string `json:"topic"`
	Busy  bool   `json:"busy"`
}

type voiceRequest struct {
	Text string `json:"text"`
}

func voiceDir() string { return filepath.Join(filepath.Dir(axon.EnvPath()), "voice") }

func voicePath(pid int, suffix string) string {
	return filepath.Join(voiceDir(), strconv.Itoa(pid)+suffix)
}

// watchVoiceInbox keeps this process's presence current and sends each
// request it finds to out while idle() holds. The returned stop ends it and
// comes back once its files are gone.
func watchVoiceInbox(ctx context.Context, presence func() voicePresence, out chan<- voiceRequest) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	gone := make(chan struct{})
	go func() {
		defer close(gone)
		voiceInbox(ctx, presence, out)
	}()
	return func() {
		cancel()
		<-gone
	}
}

func voiceInbox(ctx context.Context, presence func() voicePresence, out chan<- voiceRequest) {
	_ = os.MkdirAll(voiceDir(), 0o700)
	pid := os.Getpid()
	me, in := voicePath(pid, ".json"), voicePath(pid, ".in.json")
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
			var r voiceRequest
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
