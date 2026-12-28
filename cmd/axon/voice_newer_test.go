package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/update"
)

// newerVoice runs a voice whose program file a test may replace. ended gets
// what the voice ends with.
func newerVoice(t *testing.T) (exe string, ended chan error) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ax") // short: socket paths are limited to about 100 letters
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	for _, k := range []string{"XDG_CONFIG_HOME", "HOME", "AppData", "USERPROFILE"} {
		t.Setenv(k, dir)
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{"arecord", "aplay", "rec", "play"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	exe = filepath.Join(dir, "axon.exe")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	rests, every, where := voiceRests, newerEvery, executable
	voiceRests, newerEvery, executable = 200*time.Millisecond, 20*time.Millisecond, func() (string, error) { return exe, nil }
	ended = make(chan error, 1)
	go func() { ended <- runVoice(&voiceHub{said: &saidFile{dir: filepath.Join(voiceDir(), "unsaid")}}, true) }()
	t.Cleanup(func() { voiceRests, newerEvery, executable = rests, every, where })
	return exe, ended
}

// put makes a program the one at exe, the way an update does.
func put(t *testing.T, exe, program string) {
	t.Helper()
	b, err := os.ReadFile(program)
	if err == nil {
		err = os.WriteFile(exe+".new", b, 0o755)
	}
	if err == nil {
		err = update.Swap(exe, exe+".new")
	}
	if err != nil {
		t.Fatal(err)
	}
}

// The user updates nothing and restarts nothing: the voice moves to the newer
// axon by itself, and leaves its place free for it.
func TestTheVoiceMovesToANewerAxonByItself(t *testing.T) {
	if testing.Short() {
		t.Skip("builds axon")
	}
	next, _ := realAxons(t)
	exe, ended := newerVoice(t)
	broken := filepath.Join(t.TempDir(), "broken")
	if err := os.WriteFile(broken, []byte("not a program"), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, exe, broken)
	select {
	case err := <-ended:
		t.Fatalf("it left for a program that does not run: %v", err)
	case <-time.After(time.Second):
	}
	put(t, exe, next)
	select {
	case err := <-ended:
		if !errors.Is(err, errNewerVoice) {
			t.Fatalf("the voice ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the voice stays on the old version")
	}
}

// Whoever is talking to Axon, or just did, is not interrupted by an update.
func TestAnUpdateWaitsUntilTheVoiceRests(t *testing.T) {
	was := voiceRests
	voiceRests = time.Hour
	t.Cleanup(func() { voiceRests = was })
	_, c := newWorld(t)
	c.post(vevent{kind: evKeyDown})
	waitState(t, c, vRecording)
	c.post(vevent{kind: evRenew})
	time.Sleep(200 * time.Millisecond)
	c.post(vevent{kind: evChord})
	waitState(t, c, vIdle)
	c.post(vevent{kind: evRenew}) // "again" still has something to say
	time.Sleep(50 * time.Millisecond)
	if c.renewed() {
		t.Fatal("the voice left while it was needed")
	}
}
