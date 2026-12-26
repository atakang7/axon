package feedback

import (
	"testing"
	"time"
)

func TestResultsThatComeTogetherRingOnce(t *testing.T) {
	var r Ring
	at := time.Now()
	for i, c := range []struct {
		after time.Duration
		news  News
		want  bool
	}{
		{0, News{}, true},
		{time.Second, News{}, false},
		{time.Minute, News{}, false},
		{time.Minute, News{Question: true}, true},
		{time.Minute, News{Trouble: true}, true},
		{time.Minute, News{Asked: true}, true},
		{time.Minute, News{Answer: true}, true},
		{2 * time.Minute, News{}, false},
		{3 * time.Minute, News{}, true}, // two minutes of quiet are over
		{-time.Hour, News{}, true},      // the clock was put back
	} {
		if got := r.Sounds(c.news, at.Add(c.after)); got != c.want {
			t.Errorf("%d: sounds %v, want %v", i, got, c.want)
		}
	}
	if r.Missed(); !r.Sounds(News{}, at) {
		t.Error("a sound nobody could hear counts")
	}
}
