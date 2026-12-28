package netx

import (
	"bytes"
	"testing"
)

// Every message comes out as it went in, one line each.
func FuzzLines(f *testing.F) {
	f.Add([]byte("a\nb\r\n\n{\"x\":1}"))
	f.Fuzz(func(t *testing.T, sent []byte) {
		var got [][]byte
		s := Lines(bytes.NewReader(sent))
		for s.Scan() {
			got = append(got, bytes.Clone(s.Bytes()))
		}
		if s.Err() != nil {
			t.Fatal(s.Err())
		}
		want := bytes.Split(sent, []byte("\n"))
		if len(want[len(want)-1]) == 0 {
			want = want[:len(want)-1]
		}
		if len(got) != len(want) {
			t.Fatalf("%d messages of %d", len(got), len(want))
		}
		for i := range want {
			if !bytes.Equal(got[i], bytes.TrimSuffix(want[i], []byte("\r"))) {
				t.Fatalf("message %d reads %q, was %q", i, got[i], want[i])
			}
		}
	})
}
