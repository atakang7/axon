package voice

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"

	axon "github.com/atakang7/axon/v2/runtime"
)

// Axon Voice inbox: every axon UI bridge announces itself in voiceDir() as
// <pid>.json (folder, topic) and takes requests that `axon voice` drops as
// <pid>.in.json, between turns. The answer is written to the request's Reply
// path so axon voice can speak it.

// Presence is one live coding-agent instance's heartbeat file in Dir().
type Presence struct {
	PID   int    `json:"pid"`
	Cwd   string `json:"cwd"`
	Topic string `json:"topic"`
	Busy  bool   `json:"busy"`
}

// Request is an instruction dropped by Axon Voice into a coding agent's inbox.
type Request struct {
	Text  string `json:"text"`
	Reply string `json:"reply"`
}

// Dir returns the directory holding voice presence, inbox, memory, and logs.
func Dir() string { return filepath.Join(filepath.Dir(axon.EnvPath()), "voice") }

// Path returns the path for a process-scoped file under Dir().
func Path(pid int, suffix string) string {
	return filepath.Join(Dir(), strconv.Itoa(pid)+suffix)
}

func voiceDir() string                   { return Dir() }
func voicePath(pid int, s string) string { return Path(pid, s) }

// WatchInbox keeps this process's presence current and sends each
// request it finds to out while idle holds. It stops when ctx ends and
// removes its files.
func WatchInbox(ctx context.Context, presence func() Presence, out chan<- Request) {
	_ = os.MkdirAll(Dir(), 0o700)
	pid := os.Getpid()
	me, in := Path(pid, ".json"), Path(pid, ".in.json")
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
			var r Request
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
