package telegram

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Words written while forwarding come before what is forwarded, as a message of
// their own. Taken alone, "fix this" says nothing, and what a customer wrote
// would pass for the user's own order.
func TestWhatIsForwardedStaysWithItsWords(t *testing.T) {
	g := start(t)
	msg := func(id, date int64, more string) {
		g.add(id, fmt.Sprintf(`"message":{"message_id":%d,"date":%d,"chat":{"id":7},%s}`, id, date, more))
	}
	const ayse, note = `"forward_origin":{"type":"user","sender_user":{"first_name":"Ayşe"}}`, `"voice":{"file_id":"v"}`
	msg(1, 100, `"text":"fix this"`)
	time.AfterFunc(20*time.Millisecond, func() {
		msg(2, 100, ayse+`,"text":"The cart is empty."`)
		msg(3, 101, ayse+`,"photo":[{"file_id":"p"}]`)
	})
	got := g.next(t, 0)
	if len(got) != 1 || got[0].ID != "1" || got[0].Mark != 3 || len(got[0].Files) != 1 ||
		got[0].Text != "fix this\nThe user forwarded this from Ayşe:\nThe cart is empty." {
		t.Fatalf("%+v", got)
	}

	msg(4, 200, ayse+`,"text":"stop"`) // Ayşe's word, not the user's
	msg(5, 300, `"text":"answer them"`)
	msg(6, 300, `"forward_origin":{"type":"hidden_user","sender_user_name":"Can"},`+note)
	msg(7, 400, `"text":"and the shop"`)
	msg(8, 400, `"text":"make it blue"`)
	msg(9, 500, ayse+`,"text":"much later"`)
	got = g.next(t, 3)
	want := []string{"The user forwarded this from Ayşe:\nstop", "answer them\nThe user forwarded this from Can:",
		"and the shop", "make it blue", "The user forwarded this from Ayşe:\nmuch later"}
	if len(got) != len(want) || got[1].Voice != "v" {
		t.Fatalf("%+v", got)
	}
	for i := range want {
		if got[i].Text != want[i] {
			t.Errorf("got  %q\nwant %q", got[i].Text, want[i])
		}
	}
}

func TestALongTextComesBackTogether(t *testing.T) {
	g := start(t)
	long := strings.Repeat("a", mostText)
	g.add(1, `"message":{"message_id":1,"date":5,"chat":{"id":7},"text":"`+long+`"}`)
	time.AfterFunc(20*time.Millisecond, func() {
		g.add(2, `"message":{"message_id":2,"date":5,"chat":{"id":7},"text":"the end"}`)
	})
	if got := g.next(t, 0); len(got) != 1 || got[0].Text != long+"\nthe end" {
		t.Fatalf("%d messages", len(got))
	}
}
