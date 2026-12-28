package feedback

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/stream"
)

// blocked puts a folder where the file is, which nobody can write into.
func blocked(t *testing.T, file string) {
	t.Helper()
	if err := errors.Join(os.Rename(file, file+".aside"), os.Mkdir(file, 0o700)); err != nil {
		t.Fatal(err)
	}
}

// A result that did not reach the user is news again, also while nothing can be
// written.
func TestNewsThatDidNotArriveComesBackWhileNothingCanBeWritten(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "stream")
	known := stream.Open(file)
	if err := known.Say("a", "b"); err != nil {
		t.Fatal(err)
	}
	r := New(nil)
	r.Keep(known, filepath.Join(dir, "waiting.json"))
	blocked(t, file)
	n := r.Tell(control.WorkCard{ID: "1", Machine: "pc", Headline: "The blog has tags"})
	if !r.claim(n.ID) {
		t.Fatal("not free")
	}
	r.Told(n.ID, false)
	if again := r.Latest(); again == n.ID || !r.Claim(again) {
		t.Fatal("it is lost")
	}
}
