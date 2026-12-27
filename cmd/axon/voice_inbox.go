package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"

	axon "github.com/atakang7/axon/v2"
)

// Axon Voice inbox: every axon UI bridge announces itself in voiceDir() as
// <pid>.json (folder, topic) and takes requests that `axon voice` drops as
// <pid>.in.json. One that comes during a turn waits for it to end, on disk as
// <pid>.said-<time>.json: what is left there when the window closes was never
// begun, and the service tells the user so.

type voicePresence struct {
	PID   int    `json:"pid"`
	Cwd   string `json:"cwd"`
	Topic string `json:"topic"`
	Busy  bool   `json:"busy"`
}

type voiceRequest struct {
	Text  string `json:"text"`
	begun func() // its turn started: it need not be kept any more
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
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	var last []byte
	var waiting []voiceRequest
	for {
		p := presence()
		if data, _ := json.Marshal(p); string(data) != string(last) {
			if atomicfile.Write(me, data, 0o600) == nil {
				last = data
			}
		}
		// Moved, so that the next one has room. A file still held is taken next time.
		kept := voicePath(pid, fmt.Sprintf(".said-%d.json", time.Now().UnixNano()))
		if os.Rename(in, kept) == nil {
			var r voiceRequest
			data, err := atomicfile.Read(kept)
			if err == nil && (json.Unmarshal(data, &r) != nil || r.Text == "") {
				os.Remove(kept)
			} else if err == nil {
				r.begun = func() { os.Remove(kept) }
				waiting = append(waiting, r)
			}
		}
		var next voiceRequest
		var give chan<- voiceRequest
		if len(waiting) > 0 {
			next, give = waiting[0], out
		}
		select {
		case <-ctx.Done():
			return
		case give <- next:
			waiting = waiting[1:]
		case <-t.C:
		}
	}
}
