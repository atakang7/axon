package audio

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/atakang7/axon/v2/internal/proctree"
)

// PlainVoice says text with the voice that comes with the computer. It needs no
// network and no key, so it is there when the real voice is not. It returns
// when the text is spoken or ctx ends, and does nothing where there is none.
func PlainVoice(ctx context.Context, text string) {
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return
	}
	name, args := plainVoice(runtime.GOOS, func(p string) bool { _, err := exec.LookPath(p); return err == nil })
	if name == "" {
		return
	}
	cmd := proctree.Command(ctx, name, args...)
	// Never as an argument: a text may begin with a dash or hold quotes.
	cmd.Env = append(os.Environ(), "AXON_SAY="+text)
	cmd.Stdin = strings.NewReader(text)
	_ = cmd.Run()
}

func plainVoice(goos string, has func(string) bool) (string, []string) {
	switch goos {
	case "windows":
		return "powershell.exe", []string{"-NoProfile", "-NonInteractive", "-Command",
			"Add-Type -AssemblyName System.Speech; (New-Object System.Speech.Synthesis.SpeechSynthesizer).Speak($env:AXON_SAY)"}
	case "darwin":
		return "say", nil // reads what is piped in
	}
	for _, v := range []struct {
		name string
		args []string
	}{{"espeak-ng", []string{"--stdin"}}, {"espeak", []string{"--stdin"}}, {"spd-say", []string{"--wait", "--pipe-mode"}}} {
		if has(v.name) {
			return v.name, v.args
		}
	}
	return "", nil
}
