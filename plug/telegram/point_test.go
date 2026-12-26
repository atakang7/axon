package telegram

import (
	"fmt"
	"testing"

	"github.com/atakang7/axon/v2/internal/phone"
)

func TestWhatTheUserPointsAtComesAlong(t *testing.T) {
	g := start(t)
	g.add(1, `"message":{"message_id":5,"chat":{"id":7},"text":"👍 like here and there!",
		"entities":[{"type":"bold","offset":0,"length":2},{"type":"text_link","offset":8,"length":4,"url":"https://a.b"},{"type":"text_link","offset":17,"length":5,"url":"https://c.d"}],
		"quote":{"text":"the second"},"reply_to_message":{"message_id":4,"text":"the first, the second"}}`)
	g.add(2, `"message":{"message_id":6,"chat":{"id":7},"text":"this one","reply_to_message":{"message_id":3,"photo":[{"file_id":"s"},{"file_id":"b"}],"voice":{"file_id":"v"}}}`)
	want := []phone.Event{
		{Mark: 1, ID: "5", Text: "👍 like here (https://a.b) and there (https://c.d)!", ReplyTo: "4", Was: "the first, the second", Quote: "the second"},
		{Mark: 2, ID: "6", Text: "this one", ReplyTo: "3", WasVoice: "v", WasFiles: []phone.File{{Ref: "b"}}},
	}
	if got := g.next(t, 0); fmt.Sprintf("%+v", got) != fmt.Sprintf("%+v", want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}
