package main

import (
	"encoding/json"
	"testing"
)

// What the user said last is what holds, whichever machine heard it.
func TestTheNewestWishAboutQuietHolds(t *testing.T) {
	at := func(dir string) {
		t.Setenv("XDG_CONFIG_HOME", dir)
		t.Setenv("AppData", dir)
		t.Setenv("HOME", dir)
	}
	pc, lab, part := t.TempDir(), t.TempDir(), &sharedPrefs{}
	take := func(dir string) json.RawMessage {
		at(dir)
		raw, err := part.Take()
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	meet := func() {
		a, b := take(pc), take(lab)
		at(pc)
		if err := part.Merge("lab", b); err != nil {
			t.Fatal(err)
		}
		at(lab)
		if err := part.Merge("pc", a); err != nil {
			t.Fatal(err)
		}
	}
	is := func(want bool) {
		t.Helper()
		for _, dir := range []string{pc, lab} {
			if at(dir); quiet() != want {
				t.Fatalf("quiet in %s is %v", dir, !want)
			}
		}
	}
	at(pc)
	saveVoicePrefs(voicePrefs{NotificationsMuted: true})
	meet()
	is(true)
	at(lab)
	saveVoicePrefs(voicePrefs{})
	meet()
	meet()
	is(false)
}
