package together

import (
	"path/filepath"
	"testing"
	"time"
)

func TestAMachineLearnsHowSteadyItIs(t *testing.T) {
	live := func(file string, from time.Time, days, hours int) int {
		now, level := from, 0
		for d := range days {
			a := &Awake{File: file, now: func() time.Time { return now }} // started anew each day
			for now = from.AddDate(0, 0, d); now.Before(from.AddDate(0, 0, d).Add(time.Duration(hours) * time.Hour)); now = now.Add(time.Minute) {
				level = a.Level()
			}
		}
		return level
	}
	start := time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	lab, laptop := filepath.Join(t.TempDir(), "a.json"), filepath.Join(t.TempDir(), "a.json")
	if got := live(lab, start, 1, 1); got != 1 {
		t.Errorf("new: %d", got)
	}
	if got := live(lab, start, 20, 24); got < 7 {
		t.Errorf("never off: %d", got)
	}
	if got := live(laptop, start, 20, 6); got > 3 {
		t.Errorf("on six hours a day: %d", got)
	}
	if got := live(lab, start.AddDate(0, 2, 0), 1, 1); got != 1 {
		t.Errorf("off for a month: %d", got)
	}
}
