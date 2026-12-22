package voice

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestTwoProgramsHoldOneConversation(t *testing.T) {
	dir := t.TempDir()
	pc, phone := LoadCompanionMemory(dir), LoadCompanionMemory(dir)
	now := time.Now()
	pc.Record(now, "User", "build the shop")
	phone.Record(now.Add(time.Second), "User", "make it green")
	pc.Record(now.Add(2*time.Second), "Axon Voice", "It is green.")
	got := phone.RecentTurns()
	if len(got) != 3 || got[0].Text != "build the shop" || got[1].Text != "make it green" || got[2].Text != "It is green." {
		t.Fatalf("the conversation was torn: %+v", got)
	}
}

func TestLongSpeechIsNotCutInsideALetter(t *testing.T) {
	m := LoadCompanionMemory(t.TempDir())
	m.Record(time.Now(), "User", "a"+strings.Repeat("ş", 1000))
	turns := m.RecentTurns()
	if len(turns) != 1 || !utf8.ValidString(turns[0].Text) || len(turns[0].Text) < 1190 {
		t.Fatalf("kept %+v", turns)
	}
}
