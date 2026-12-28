package records

import "testing"

// A database may answer anything.
func FuzzReadRowBinaryString(f *testing.F) {
	f.Add([]byte{3, 'a', 'b', 'c', 1})
	f.Add([]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 1})
	f.Fuzz(func(t *testing.T, row []byte) {
		if v, rest, ok := readRowBinaryString(row); ok && len(v)+len(rest) >= len(row) {
			t.Fatalf("%d bytes became %d and %d", len(row), len(v), len(rest))
		}
	})
}
