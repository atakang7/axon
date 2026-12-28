package stream

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Whatever is in the file, what is said next is known to every process.
func FuzzWhateverTheFileHolds(f *testing.F) {
	f.Add([]byte(""))
	f.Add([]byte("{\"key\":\"a\",\"at\":\"2026-01-01T00:00:00Z\",\"value\":\"x\"}\n{\"key\":\"b\","))
	f.Add([]byte("null\n[]\n{}\n\x00\xff\n"))
	f.Fuzz(func(t *testing.T, held []byte) {
		file := filepath.Join(t.TempDir(), "stream")
		if err := os.WriteFile(file, held, 0o600); err != nil {
			t.Fatal(err)
		}
		s := &Stream{file: file, known: map[string]Signal{}}
		if err := s.Say("fuzz/said", "yes"); err != nil {
			t.Fatal(err)
		}
		if got := text(another(s), "fuzz/said"); got != "yes" {
			t.Fatalf("another process knows %q", got)
		}
	})
}

// Two machines that heard the same words in any order know the same.
func FuzzTheOrderOfNewsDoesNotMatter(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6})
	f.Add([]byte{0, 0, 0, 1, 0, 2, 9, 9, 9})
	f.Fuzz(func(t *testing.T, moves []byte) {
		if len(moves) > 90 {
			return
		}
		start := time.Now().Add(-time.Hour).Truncate(time.Second)
		var news []Signal
		for i := 0; i+2 < len(moves); i += 3 {
			news = append(news, Signal{
				Key:   "k" + string(rune('a'+moves[i]%3)),
				At:    start.Add(time.Duration(moves[i+1]%4) * time.Second),
				Value: []byte{'0' + moves[i+2]%10},
				Gone:  moves[i+2]%5 == 0,
			})
		}
		one, two := fresh(t), fresh(t)
		for i := range news {
			if err := one.Bring(news[i]); err != nil {
				t.Fatal(err)
			}
			if err := two.Bring(news[len(news)-1-i]); err != nil {
				t.Fatal(err)
			}
		}
		for _, k := range []string{"ka", "kb", "kc"} {
			var a, b int
			hasA, hasB := one.Get(k, &a), two.Get(k, &b)
			if hasA != hasB || a != b {
				t.Fatalf("%s: one knows %v %d, two %v %d, from %+v", k, hasA, a, hasB, b, news)
			}
		}
	})
}
