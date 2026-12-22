package audio

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestTheComputersOwnVoiceGetsTheText(t *testing.T) {
	for _, goos := range []string{"windows", "darwin", "linux"} {
		if name, _ := plainVoice(goos, func(p string) bool { return p == "espeak" }); name == "" {
			t.Error("no voice on", goos)
		}
	}
	if name, _ := plainVoice("linux", func(string) bool { return false }); name != "" {
		t.Error("found a voice that is not there")
	}
	if runtime.GOOS != "linux" {
		t.Skip("would speak aloud")
	}
	dir := t.TempDir()
	heard := filepath.Join(dir, "heard")
	if err := os.WriteFile(filepath.Join(dir, "espeak-ng"), []byte("#!/bin/sh\n/bin/cat > "+heard+"\nexec /bin/sleep 20\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	began := time.Now()
	PlainVoice(ctx, "-v it's \"off\"\nnow $HOME")
	if b, _ := os.ReadFile(heard); string(b) != `-v it's "off" now $HOME` {
		t.Errorf("it got %q", b)
	}
	if time.Since(began) > 5*time.Second {
		t.Error("it could not be stopped")
	}
}
