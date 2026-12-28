package stream

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// another is what another process sees of the same file.
func another(s *Stream) *Stream { return &Stream{file: s.file, known: map[string]Signal{}} }

func fresh(t *testing.T) *Stream { return Open(filepath.Join(t.TempDir(), "sub", "stream")) }

func text(s *Stream, key string) string {
	var v string
	s.Get(key, &v)
	return v
}

func TestTheNewestWordHoldsOnEveryMachine(t *testing.T) {
	pc, lab := fresh(t), fresh(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	meet := func() {
		t.Helper()
		for _, x := range [][2]*Stream{{pc, lab}, {lab, pc}} {
			all, err := x[0].Take()
			must(err)
			must(x[1].Merge("", all))
			must(x[1].Merge("", all))
		}
		a, _ := pc.Take()
		if b, _ := lab.Take(); string(a) != string(b) {
			t.Fatalf("they differ:\n%s\n%s", a, b)
		}
	}
	var heard []string
	lab.Listen("fact/", func(n Signal) { heard = append(heard, n.Key) })
	must(pc.Say("fact/tea", "green"))
	must(pc.Say("quiet", "yes"))
	must(lab.Say("fact/dog", "Rex <3"))
	meet()
	if text(lab, "fact/tea") != "green" || text(pc, "fact/dog") != "Rex <3" {
		t.Fatal("they do not know the same")
	}
	must(pc.Forget("fact/dog", time.Time{}))
	must(lab.Say("fact/tea", "black"))
	meet()
	if text(pc, "fact/tea") != "black" || text(lab, "fact/dog") != "" || len(pc.All("fact/")) != 1 {
		t.Fatal("the newest word does not hold")
	}
	if got := strings.Join(heard, " "); got != "fact/dog fact/tea fact/tea fact/dog" {
		t.Fatalf("heard %s", got)
	}
	must(lab.SayUntil("soon", 1, time.Now().Add(30*time.Millisecond)))
	meet()
	time.Sleep(40 * time.Millisecond)
	if _, ok := pc.Signal("soon"); ok {
		t.Fatal("it is over")
	}
}

func TestProcessesShareTheFileAndNoWordIsLost(t *testing.T) {
	first := fresh(t)
	var wg sync.WaitGroup
	for p := range 4 { // each a process of its own, and the file is written anew several times
		wg.Go(func() {
			s := another(first)
			for i := range 60 {
				if err := s.Say(fmt.Sprintf("p%d/%d", p, i%20), strings.Repeat("x", 4000)+fmt.Sprint(i)); err != nil {
					t.Error(err)
				}
			}
			for range 5 {
				time.Sleep(5 * time.Millisecond)
				s.All("")
			}
		})
	}
	wg.Wait()
	s := another(first)
	for p := range 4 {
		for i := range 20 {
			if got := text(s, fmt.Sprintf("p%d/%d", p, i)); !strings.HasSuffix(got, "x"+fmt.Sprint(40+i)) {
				t.Errorf("p%d/%d ends in %q", p, i, got[max(0, len(got)-4):])
			}
		}
	}
	if info, _ := os.Stat(first.file); info.Size() > 960*4000*2/3 {
		t.Errorf("%d bytes: old words stay", info.Size())
	}
}

// A file written anew can get the number of the one before the last, and look
// like it.
func TestAFileWithTheSameNumberIsNotTheSameFile(t *testing.T) {
	for times := range 4 {
		a := fresh(t)
		if err := a.Say("mine", "1"); err != nil {
			t.Fatal(err)
		}
		a.All("")
		// Somebody who never heard it writes the file, and writes it anew.
		_ = os.Remove(a.file)
		b := another(a)
		for i := range 40 + 70*times {
			if err := b.Say("noise", strings.Repeat("x", 4000)+fmt.Sprint(i)); err != nil {
				t.Fatal(err)
			}
		}
		a.All("")
		if text(another(a), "mine") != "1" {
			t.Errorf("lost after %d", times)
		}
	}
}

// A process that says one word and is gone cannot say it again.
func TestAWordSaidWhileTheFileIsWrittenAnew(t *testing.T) {
	first := fresh(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s := another(first)
		for i := range 300 {
			_ = s.Say("noise", strings.Repeat("x", 4000)+fmt.Sprint(i))
		}
	}()
	n := 0
	for ; ; n++ {
		select {
		case <-done:
			for i := range n {
				if text(first, fmt.Sprint("w", i)) == "" {
					t.Errorf("word %d of %d was lost", i, n)
				}
			}
			return
		default:
			if err := another(first).Say(fmt.Sprint("w", n), "1"); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestALineCutOffHidesNothing(t *testing.T) {
	s := fresh(t)
	_ = s.Say("a", "1")
	f, _ := os.OpenFile(s.file, os.O_APPEND|os.O_WRONLY, 0)
	_, _ = f.WriteString(`{"k":"b","at":`) // the power went
	_ = f.Close()
	if err := another(s).Say("c", "3"); err != nil {
		t.Fatal(err)
	}
	if n := another(s); text(n, "a") != "1" || text(n, "c") != "3" || text(s, "c") != "3" {
		t.Fatal("a whole word was lost")
	}
}

// The file is written anew at once and leaves nothing behind. (On Windows it
// once could not be replaced while it was being read, and every word waited.)
func TestTheFileStaysShort(t *testing.T) {
	s := fresh(t)
	begin := time.Now()
	for i := range 300 {
		if err := s.Say("noise", strings.Repeat("x", 4000)+fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	if took := time.Since(begin); took > 20*time.Second {
		t.Errorf("300 words took %v", took)
	}
	left, err := os.ReadDir(filepath.Dir(s.file))
	if err != nil || len(left) != 2 { // it and its lock
		t.Fatal(left, err)
	}
	if info, err := left[0].Info(); err != nil || info.Size() > slack+8<<10 {
		t.Fatal(info.Size(), err)
	}
}

// What was said last is the newest, also on a computer whose clock stands still
// for a while, as Windows' does.
func TestWhatIsSaidLastIsNewest(t *testing.T) {
	s, at := New(), time.Now()
	s.clock = func() time.Time { return at }
	var last time.Time
	for _, w := range [][2]string{{"a", "1"}, {"a", "2"}, {"b", "1"}, {"a", "3"}, {"c", "1"}} {
		if err := s.Say(w[0], w[1]); err != nil {
			t.Fatal(err)
		}
		got, _ := s.Signal(w[0])
		if !got.At.After(last) {
			t.Errorf("%v is not newer than what was said before it: %s, %s", w, got.At, last)
		}
		last = got.At
	}
	at = at.Add(-time.Hour) // set back by its user
	_ = s.Say("d", "1")
	if got, _ := s.Signal("d"); got.At.After(at.Add(time.Second)) {
		t.Errorf("the clock is not believed: %s", got.At)
	}
}

func TestWhatCannotBeWrittenIsKeptInMindAndWrittenLater(t *testing.T) {
	was := owedEvery
	owedEvery = 20 * time.Millisecond
	file := filepath.Join(t.TempDir(), "stream")
	s := Open(file)
	t.Cleanup(func() { // nothing tries again while the time is put back
		s.mu.Lock()
		defer s.mu.Unlock()
		owedEvery = was
	})
	if err := s.Say("a", "one"); err != nil {
		t.Fatal(err)
	}
	if err := s.Say("e", "five"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(file, file+".aside"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(file, 0o700); err != nil { // nobody can write into a folder
		t.Fatal(err)
	}
	s.Keep("b", "first")
	s.Keep("b", "two")
	s.Keep("c", "three")
	s.Drop("e", time.Time{})
	if s.Say("d", "four") == nil {
		t.Error("Say said it was written")
	}
	if text(s, "a") != "one" || text(s, "b") != "two" || text(s, "c") != "three" || text(s, "d") != "" || text(s, "e") != "" {
		t.Fatalf("while it can't write, it knows %q %q %q %q", text(s, "a"), text(s, "b"), text(s, "c"), text(s, "d"))
	}
	time.Sleep(3 * owedEvery) // it tries in vain
	s.mu.Lock()               // or it writes a new file in between, and the old one replaces that
	err := errors.Join(os.Remove(file), os.Rename(file+".aside", file))
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		again := New() // as another process reads it
		again.file = file
		if text(again, "a") == "one" && text(again, "b") == "two" && text(again, "c") == "three" && text(again, "e") == "" {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("after a restart it knows %q %q %q", text(again, "a"), text(again, "b"), text(again, "c"))
		}
	}
}
