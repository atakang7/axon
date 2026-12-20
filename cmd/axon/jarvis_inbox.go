package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"time"

	axon "github.com/atakang7/axon/v2"
)

// Jarvis inbox: every axon UI bridge announces itself in jarvisDir() as
// <pid>.json (folder, topic) and takes requests that `axon jarvis` drops as
// <pid>.in.json, between turns. The answer is written to the request's Reply
// path so jarvis can speak it.

type jarvisPresence struct {
	PID   int    `json:"pid"`
	Cwd   string `json:"cwd"`
	Topic string `json:"topic"`
	Busy  bool   `json:"busy"`
}

type jarvisRequest struct {
	Text  string `json:"text"`
	Reply string `json:"reply"`
}

func jarvisDir() string { return filepath.Join(filepath.Dir(axon.EnvPath()), "jarvis") }

func jarvisPath(pid int, suffix string) string {
	return filepath.Join(jarvisDir(), strconv.Itoa(pid)+suffix)
}

// writeAtomic writes via a temp file and rename, so a reader never sees half.
func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// watchJarvisInbox keeps this process's presence current and sends each
// request it finds to out while idle() holds. It stops when ctx ends and
// removes its files.
func watchJarvisInbox(ctx context.Context, presence func() jarvisPresence, out chan<- jarvisRequest) {
	_ = os.MkdirAll(jarvisDir(), 0o700)
	pid := os.Getpid()
	me, in := jarvisPath(pid, ".json"), jarvisPath(pid, ".in.json")
	defer os.Remove(me)
	defer os.Remove(in)
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	var last []byte
	for {
		p := presence()
		if data, _ := json.Marshal(p); string(data) != string(last) {
			if writeAtomic(me, data) == nil {
				last = data
			}
		}
		if !p.Busy {
			if data, err := os.ReadFile(in); err == nil {
				os.Remove(in)
				var r jarvisRequest
				if json.Unmarshal(data, &r) == nil && r.Text != "" {
					select {
					case out <- r:
					case <-ctx.Done():
						return
					}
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
