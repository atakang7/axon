package timers

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/stream"
)

type clock struct {
	mu sync.Mutex
	at time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.at }
func (c *clock) pass(d time.Duration) {
	c.mu.Lock()
	c.at = c.at.Add(d)
	c.mu.Unlock()
}

var ctx = context.Background()

func open(t *testing.T, file string, c *clock) *Store {
	t.Helper()
	s := New(stream.Open(file))
	s.now = c.now
	return s
}

// rings is what the user hears at this moment; heard says whether they do.
func rings(s *Store, heard bool) string {
	var lines []string
	s.ringDue(func(_ Timer, line string, told func()) {
		lines = append(lines, line)
		if heard {
			told()
		}
	})
	return strings.Join(lines, " ")
}

func TestATimerSurvivesRestartsAndSleep(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sub", "stream")
	c := &clock{at: time.Now()}
	due := c.at.Add(10 * time.Minute)
	s := open(t, file, c)
	if _, err := s.Set(ctx, 10*time.Minute, "  pasta "); err != nil {
		t.Fatal(err)
	}
	c.pass(9 * time.Minute)
	if got := rings(s, true); got != "" {
		t.Fatalf("too early: %q", got)
	}
	s = open(t, file, c) // restarted, and the computer slept through it
	c.pass(31 * time.Minute)
	if got := rings(s, false); got != "Time's up: pasta. It was due "+When(due, c.at)+"." /* "yesterday" around midnight */ {
		t.Fatalf("after sleep: %q", got)
	}
	if got := rings(s, false); got != "" {
		t.Fatalf("rang twice: %q", got)
	}
	s = open(t, file, c) // nobody had heard it
	if got := rings(s, true); !strings.HasPrefix(got, "Time's up: pasta.") {
		t.Fatalf("lost: %q", got)
	}
	if got := rings(open(t, file, c), true); got != "" {
		t.Fatalf("told again: %q", got)
	}
	_, _ = s.Set(ctx, time.Minute, "")
	c.pass(7 * time.Hour)
	if got := rings(open(t, file, c), true); got != "" {
		t.Fatalf("hours too late: %q", got)
	}
}

// People cancel a timer by what it is for, and hear the next one first.
func TestTimersAreCancelledByName(t *testing.T) {
	s := open(t, filepath.Join(t.TempDir(), "t.json"), &clock{at: time.Now()})
	for i, label := range []string{"Laundry", "Pasta", "Tea", "Bread", "Eggs"} {
		if x, err := s.Set(ctx, time.Duration(10-i)*time.Hour, label); err != nil || x.Label != label || x.ID == "" {
			t.Fatal(x, err)
		}
	}
	list := func() string {
		all, err := s.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, x := range all {
			names = append(names, x.Label)
		}
		return strings.Join(names, " ")
	}
	if got := list(); got != "Eggs Bread Tea Pasta Laundry" {
		t.Errorf("order: %s", got)
	}
	if n, err := s.Cancel(ctx, "the pasta timer"); n != 1 || err != nil {
		t.Errorf("cancelled %d, %v", n, err)
	}
	if n, _ := s.Cancel(ctx, "car"); n != 0 || list() != "Eggs Bread Tea Laundry" {
		t.Errorf("an unknown name cancelled %d", n)
	}
	if n, _ := s.Cancel(ctx, ""); n != 4 || list() != "" {
		t.Errorf("all cancelled %d", n)
	}
	if _, err := s.Set(ctx, 0, "x"); err == nil {
		t.Error("a timer without a time was taken")
	}
}

func TestRunRingsATimerSetWhileItWaits(t *testing.T) {
	s := New(stream.Open(filepath.Join(t.TempDir(), "stream")))
	run, stop := context.WithCancel(ctx)
	rang, done := make(chan string, 4), make(chan struct{})
	go func() {
		s.Run(run, func(_ Timer, line string, told func()) { told(); rang <- line })
		close(done)
	}()
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	_, _ = s.Set(ctx, 50*time.Millisecond, "timer")
	select {
	case got := <-rang:
		if got != "Your timer is done." || time.Since(start) < 50*time.Millisecond {
			t.Errorf("%q after %s", got, time.Since(start))
		}
	case <-time.After(5 * time.Second):
		t.Error("never rang")
	}
	stop()
	<-done
}

// "Every morning" comes back after it was heard, slept through or missed for
// days, until it is cancelled.
func TestAReminderThatComesBack(t *testing.T) {
	file := filepath.Join(t.TempDir(), "stream")
	c := &clock{at: time.Date(2026, 3, 2, 8, 0, 0, 0, time.Local)} // a Monday
	s := open(t, file, c)
	if _, err := s.SetEvery(ctx, time.Hour, "pills", "day"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetEvery(ctx, time.Hour, "pills", "blue moon"); err == nil {
		t.Fatal("every blue moon")
	}
	for day := range 3 {
		if got := rings(s, true); got != "" {
			t.Fatalf("day %d, too early: %q", day, got)
		}
		c.pass(time.Hour)
		if got := rings(s, true); got != "Time's up: pills." {
			t.Fatalf("day %d: %q", day, got)
		}
		s = open(t, file, c)
		c.pass(23 * time.Hour)
	}
	c.pass(5*24*time.Hour + 8*time.Hour) // the computer was off for days
	if got := rings(s, true); got != "" {
		t.Fatalf("an old one: %q", got)
	}
	c.pass(17 * time.Hour)
	var told func()
	s.ringDue(func(_ Timer, _ string, f func()) { told = f })
	if told == nil {
		t.Fatal("it did not come back")
	}
	told()
	if got := rings(open(t, file, c), true); got != "" {
		t.Fatalf("told again: %q", got)
	}
	if n, err := s.Cancel(ctx, "pills"); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	told() // heard while it was cancelled
	c.pass(24 * time.Hour)
	if got := rings(open(t, file, c), true); got != "" {
		t.Fatalf("cancelled: %q", got)
	}
}

func TestNextIsTheSameTimeOnTheWall(t *testing.T) {
	friday := time.Date(2026, 3, 27, 9, 0, 0, 0, time.Local)
	for every, want := range map[string]time.Time{
		"hour": friday.Add(time.Hour), "day": friday.AddDate(0, 0, 1),
		"weekday": friday.AddDate(0, 0, 3), "week": friday.AddDate(0, 0, 7),
		"20 minutes": friday.Add(20 * time.Minute), "2 weeks": friday.AddDate(0, 0, 14),
		"month": friday.AddDate(0, 1, 0), "3 Months": friday.AddDate(0, 3, 0), "year": friday.AddDate(1, 0, 0),
	} {
		if got := Next(friday, friday, every); !got.Equal(want) {
			t.Errorf("every %s: %v", every, got)
		}
	}
}

// Rent on the 31st is the last day of a shorter month, and the 31st again after.
func TestTheEndOfTheMonthStaysTheEndOfTheMonth(t *testing.T) {
	due := time.Date(2027, 1, 31, 9, 0, 0, 0, time.Local)
	every := Settle("months", due)
	for _, want := range []string{"2027-02-28", "2027-03-31", "2027-04-30", "2027-05-31"} {
		if due = Next(due, due, every); due.Format("2006-01-02 15:04") != want+" 09:00" {
			t.Fatalf("%s, want %s", due, want)
		}
		if every = Settle(every, due); every != "month on day 31" { // handed to another computer
			t.Fatal(every)
		}
	}
	if got := Settle(every, due.AddDate(0, 0, 5)); got != "month" { // moved to the 5th
		t.Error(got)
	}
	leap := time.Date(2028, 2, 29, 9, 0, 0, 0, time.Local)
	if got := Next(leap, leap.AddDate(3, 0, 5), Settle("year", leap)); !got.Equal(leap.AddDate(4, 0, 0)) {
		t.Error(got)
	}
	// Off for months: the next one, not all of them.
	if got := Next(leap, leap.Add(1000*time.Hour+time.Minute), "20 minutes"); !got.Equal(leap.Add(1000*time.Hour + 20*time.Minute)) {
		t.Error(got)
	}
	for _, no := range []string{"2 weekdays", "0 days", "blue moon", "week on day 31", "minutes and a half", "1000 days"} {
		if Known(no) {
			t.Errorf("every %s", no)
		}
	}
}

func TestAxonCountsTheTimeItself(t *testing.T) {
	friday := time.Date(2026, 12, 18, 22, 37, 12, 5e8, time.Local)
	for _, c := range []struct {
		at, every string
		want      time.Time
	}{
		{"23:00", "", time.Date(2026, 12, 18, 23, 0, 0, 0, time.Local)},
		{"9:00", "", time.Date(2026, 12, 19, 9, 0, 0, 0, time.Local)},
		{"09:00", "weekday", time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local)},
		{"2026-12-24 18:30", "", time.Date(2026, 12, 24, 18, 30, 0, 0, time.Local)},
		{"2026-12-24T18:30", "", time.Date(2026, 12, 24, 18, 30, 0, 0, time.Local)},
	} {
		n, err := Until(c.at, friday, c.every)
		if got := friday.Add(time.Duration(n) * time.Second); err != nil || got.Before(c.want) || got.Sub(c.want) >= time.Second {
			t.Errorf("%s %s: %v %v", c.at, c.every, got, err)
		}
	}
	for _, bad := range []string{"nine", "25:00", "2026-12-18 09:00"} {
		if n, err := Until(bad, friday, ""); err == nil {
			t.Errorf("%s: %d", bad, n)
		}
	}
}

// A name in capitals is the same name, whatever keyboard it was typed on.
func TestATimerIsFoundInTurkishCapitals(t *testing.T) {
	for said, label := range map[string]string{
		"ÇAYI": "çayı", "IŞIK": "ışık", "PİZZA": "pizza", "THE PİLAV TİMER": "pilav", "fırın": "FIRIN",
	} {
		if !Means(said, "t1", label) {
			t.Errorf("%q is not %q", said, label)
		}
	}
	if Means("çay", "t1", "kahve") {
		t.Error("tea is coffee")
	}
}

// A computer that was off over the weekend still tells what it was asked to, and
// says which day that was. It is told once.
func TestAReminderOutlastsAWeekend(t *testing.T) {
	// To come, because the stream forgets by the real clock.
	friday := time.Date(2099, 3, 6, 16, 0, 0, 0, time.Local)
	for name, x := range map[string]struct {
		label, every string
		off          time.Duration
		want         string
	}{
		"once":               {"pay the rent", "", 65 * time.Hour, "Time's up: pay the rent. It was due on Friday at 17:00."},
		"the next morning":   {"pay the rent", "", 16 * time.Hour, "Time's up: pay the rent. It was due yesterday at 17:00."},
		"after a holiday":    {"pay the rent", "", 14 * 24 * time.Hour, "Time's up: pay the rent. It was due on 6 March at 17:00."},
		"far too late":       {"pay the rent", "", 40 * 24 * time.Hour, ""},
		"every month":        {"pay the rent", "month", 65 * time.Hour, "Time's up: pay the rent. It was due on Friday at 17:00."},
		"every week":         {"the bins", "week", 65 * time.Hour, "Time's up: the bins. It was due on Friday at 17:00."},
		"a week, much later": {"the bins", "week", 5 * 24 * time.Hour, ""},
		"every day":          {"pills", "day", 65 * time.Hour, ""},
		"for nothing":        {"", "", 65 * time.Hour, ""},
	} {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "stream")
			c := &clock{at: friday}
			if _, err := open(t, file, c).SetEvery(ctx, time.Hour, x.label, x.every); err != nil {
				t.Fatal(err)
			}
			c.pass(x.off)
			if got := rings(open(t, file, c), true); got != x.want {
				t.Errorf("heard %q, want %q", got, x.want)
			}
			if got := rings(open(t, file, c), true); got != "" {
				t.Errorf("told again: %q", got)
			}
		})
	}
}

// What rang while nobody was there can still be taken back or put off.
func TestAReminderNobodyHeardCanStillBeTakenBack(t *testing.T) {
	for _, every := range []string{"", "day"} {
		c := &clock{at: time.Now()}
		s := open(t, filepath.Join(t.TempDir(), "stream"), c)
		var rang Timer
		ring := func() (n int) {
			s.ringDue(func(t Timer, _ string, _ func()) { rang = t; n++ })
			return n
		}
		set := func() {
			t.Helper()
			if _, err := s.SetEvery(ctx, time.Minute, "pay the rent", every); err != nil {
				t.Fatal(err)
			}
			c.pass(time.Hour)
			if n := ring(); n != 1 || !s.Still(rang) {
				t.Fatalf("every %q: rang %d times", every, n)
			}
		}
		set()
		if n, err := s.Cancel(ctx, "pay the rent"); n != 1 || err != nil || s.Still(rang) {
			t.Errorf("every %q: %d cancelled, %v, still told: %v", every, n, err, s.Still(rang))
		}
		set()
		old := rang
		if _, ok, err := s.Move(ctx, rang.ID, 10*time.Minute); !ok || err != nil || s.Still(rang) {
			t.Errorf("every %q: moved %v, %v, still told: %v", every, ok, err, s.Still(rang))
		}
		s.told(old) // it was being said while they put it off
		c.pass(11 * time.Minute)
		if n := ring(); n != 1 {
			t.Errorf("every %q: put off, it rang %d times", every, n)
		}
	}
}
