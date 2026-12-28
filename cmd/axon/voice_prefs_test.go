package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// What the user said last is what holds, whichever machine heard it.
func TestTheNewestWishAboutQuietHolds(t *testing.T) {
	at := func(dir string) {
		t.Setenv("XDG_CONFIG_HOME", dir)
		t.Setenv("AppData", dir)
		t.Setenv("HOME", dir)
	}
	pc, lab := t.TempDir(), t.TempDir()
	at(pc)
	// The user asked for quiet before Axon had a stream.
	_ = os.MkdirAll(voiceDir(), 0o700)
	if err := os.WriteFile(filepath.Join(voiceDir(), "prefs.json"), []byte(`{"notifications_muted":true,"style":"dry"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	is := func(want voicePrefs) {
		t.Helper()
		for _, dir := range []string{pc, lab} {
			if at(dir); loadVoicePrefs() != want || quiet() != want.NotificationsMuted {
				t.Fatalf("%s holds %+v", dir, loadVoicePrefs())
			}
		}
	}
	meet := func() {
		at(pc)
		a := known()
		loadVoicePrefs()
		at(lab)
		b := known()
		x, _ := a.Take()
		y, _ := b.Take()
		if a.Merge("lab", y) != nil || b.Merge("pc", x) != nil {
			t.Fatal("they do not meet")
		}
	}
	meet()
	is(voicePrefs{true, "dry"})
	at(lab)
	saveVoicePrefs(voicePrefs{Style: "dry"})
	meet()
	is(voicePrefs{Style: "dry"})
}

// Axon says "I'll be quiet", so it is, also while that can't be written.
func TestQuietHoldsWhileNothingCanBeWritten(t *testing.T) {
	freshHome(t)
	saveVoicePrefs(voicePrefs{Style: "dry"})
	file := filepath.Join(filepath.Dir(voiceDir()), "stream")
	if err := errors.Join(os.Rename(file, file+".aside"), os.Mkdir(file, 0o700)); err != nil {
		t.Fatal(err)
	}
	saveVoicePrefs(voicePrefs{NotificationsMuted: true, Style: "dry"})
	if got := loadVoicePrefs(); got != (voicePrefs{true, "dry"}) {
		t.Fatalf("it holds %+v", got)
	}
}
