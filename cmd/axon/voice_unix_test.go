//go:build !windows

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/audio"
)

func TestSoundProgramFitsTheSystem(t *testing.T) {
	only := func(names ...string) func(string) bool {
		return func(n string) bool {
			for _, x := range names {
				if x == n {
					return true
				}
			}
			return false
		}
	}
	for _, c := range []struct {
		goos string
		play bool
		have []string
		want string
	}{
		{"darwin", true, []string{"play", "rec"}, "play"}, {"darwin", false, []string{"play", "rec"}, "rec"},
		{"linux", true, []string{"aplay", "pw-cat"}, "pw-cat"}, {"linux", false, []string{"parec", "arecord"}, "parec"},
	} {
		got, err := soundProgram(c.goos, c.play, 16000, only(c.have...))
		if err != nil || got[0] != c.want || !strings.Contains(strings.Join(got, " "), "16000") {
			t.Errorf("%+v: %v %v", c, got, err)
		}
	}
	if _, err := soundProgram("linux", false, 16000, only()); err == nil || !strings.Contains(err.Error(), "parec") {
		t.Errorf("nothing installed must say what to install: %v", err)
	}
}

func TestPlayerPausesResumesAndDeliversEverything(t *testing.T) {
	file := filepath.Join(t.TempDir(), "heard")
	p, err := playInto(exec.Command("sh", "-c", `cat > "$0"`, file), 8000)
	if err != nil {
		t.Fatal(err)
	}
	sound := bytes.Repeat([]byte{0, 0x40}, 8000*3/10) // 300 ms
	begin := time.Now()
	p.write(sound)
	time.Sleep(60 * time.Millisecond)
	if p.level() == 0 {
		t.Error("no level while playing")
	}
	p.pause()
	time.Sleep(200 * time.Millisecond)
	p.mu.Lock()
	fed := p.fed
	p.mu.Unlock()
	if fed >= len(sound) || p.level() != 0 {
		t.Errorf("kept playing while paused: %d of %d", fed, len(sound))
	}
	p.resume()
	p.end()
	select {
	case <-p.done():
	case <-time.After(3 * time.Second):
		t.Fatal("never finished")
	}
	if took := time.Since(begin); took < 330*time.Millisecond {
		t.Errorf("rushed through in %v", took)
	}
	if got, _ := os.ReadFile(file); !bytes.Equal(got, sound) {
		t.Errorf("delivered %d of %d bytes", len(got), len(sound))
	}
}

func TestPlayerStopsAtOnce(t *testing.T) {
	p, err := playInto(exec.Command("cat"), 8000)
	if err != nil {
		t.Fatal(err)
	}
	p.write(make([]byte, 8000*2*60))
	begin := time.Now()
	p.stop()
	p.stop()
	<-p.done()
	if took := time.Since(begin); took > 200*time.Millisecond {
		t.Errorf("took %v to go quiet", took)
	}
}

func TestRecorderKeepsWhatWasSaid(t *testing.T) {
	r, err := recordFrom(exec.Command("sh", "-c", "printf 12345678; exec sleep 5"))
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if r.stalled() {
		t.Error("stalled while recording")
	}
	if got := r.finish(); string(got) != "12345678" {
		t.Errorf("got %q", got)
	}
	gone, err := recordFrom(exec.Command("false"))
	if err != nil {
		t.Fatal(err)
	}
	<-gone.done
	if !gone.stalled() {
		t.Error("a recorder that quit is not reported")
	}
	gone.finish()
}

func TestShortcutReachesTheRunningVoice(t *testing.T) {
	dir, err := os.MkdirTemp("", "ax") // short: socket paths are limited to about 100 letters
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("HOME", dir)
	if err := sendVoiceSignal("talk"); err == nil {
		t.Fatal("talked to nobody")
	}
	l, err := listenVoiceSignals()
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	got := make(chan vevent, 4)
	ended := make(chan struct{})
	go func() { serveVoiceSignals(l, func(e vevent) { got <- e }); close(ended) }()
	if err := sendVoiceSignal("talk"); err != nil {
		t.Fatal(err)
	}
	if e := <-got; e.kind != evToggle {
		t.Fatalf("got %+v", e)
	}
	if err := sendVoiceSignal("dance"); err == nil {
		t.Error("an unknown word was accepted")
	}
	if _, err := listenVoiceSignals(); err == nil {
		t.Error("a second voice started")
	}
	if err := sendVoiceSignal("quit"); err != nil {
		t.Fatal(err)
	}
	<-ended
}

// TestRealSound plays a tone and hears it through the microphone. CI makes the
// speaker's own output the microphone.
func TestRealSound(t *testing.T) {
	if os.Getenv("AXON_REAL_SOUND") == "" {
		t.Skip("set AXON_REAL_SOUND=1 where the speaker can be recorded")
	}
	r, err := startRecording()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	p, err := openPlayer(voiceSpeakRate)
	if err != nil {
		t.Fatal(err)
	}
	p.write(cue(700, 0.8, 600, 600)[44:])
	p.end()
	<-p.done()
	time.Sleep(200 * time.Millisecond)
	if r.stalled() {
		t.Error("the recorder stalled")
	}
	pcm := r.finish()
	const frame = voiceCaptureRate * 2 / 50 // 20 ms
	loud := 0
	for i := 0; i+frame <= len(pcm); i += frame {
		if audio.RMS(pcm[i:i+frame]) > 0.05 {
			loud++
		}
	}
	if loud < 25 {
		t.Fatalf("heard %d ms of a tone of at least 700 ms, in %d bytes", loud*20, len(pcm))
	}
}

// A sound program that stopped reading must not keep "stop" from working.
func TestStopGetsThroughToAStuckSpeaker(t *testing.T) {
	const rate = 4 << 20 // so fast that the pipe is full at once
	p, err := playInto(exec.Command("sleep", "30"), rate)
	if err != nil {
		t.Fatal(err)
	}
	p.write(make([]byte, 4*rate))
	time.Sleep(200 * time.Millisecond)
	p.stop()
	select {
	case <-p.done():
	case <-time.After(3 * time.Second):
		t.Fatal("still speaking after stop")
	}
}
