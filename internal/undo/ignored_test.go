package undo

import (
	"context"
	"reflect"
	"testing"
)

// What .gitignore left out of a copy was there all the same. When the work
// takes that line away the file looks new, but it is the user's.
func TestAFileYouHadIsNotDeletedWhenItStopsBeingIgnored(t *testing.T) {
	bothWays(t, func(t *testing.T) {
		s, f, save := setup(t)
		f.put(".gitignore", ".env\nmedia/\n*.log\n")
		f.put(".env", "KEY=mine")
		f.put("media/cat.jpg", "cat")
		f.put("src/a.log", "log")
		f.put("cache/.gitignore", "*")
		f.put("cache/big", "slow to make")
		before, from := f.all(), save()
		f.put(".gitignore", "")
		f.rm("cache/.gitignore")
		f.put("new.txt", "made by the work")
		f.put("src/new.txt", "made by the work")
		to := save()
		files, err := s.Undo(context.Background(), f.dir, from, to, false)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{".gitignore", "new.txt", "src/new.txt"}; !reflect.DeepEqual(files, want) {
			t.Errorf("took back %v, not %v", files, want)
		}
		delete(before, "cache/.gitignore") // left out itself, so there is no copy of it
		if all := f.all(); !reflect.DeepEqual(all, before) {
			t.Errorf("left with %v\nbefore it was %v", all, before)
		}
	})
}

// A folder that is ignored from now on and deleted still comes back.
func TestWhatWasDeletedAndThenIgnoredComesBack(t *testing.T) {
	bothWays(t, func(t *testing.T) {
		s, f, save := setup(t)
		f.put("dist/app.js", "app")
		from := save()
		f.rm("dist")
		f.put(".gitignore", "dist/\n")
		to := save()
		if _, err := s.Undo(context.Background(), f.dir, from, to, false); err != nil {
			t.Fatal(err)
		}
		if all := f.all(); all["dist/app.js"] != "app" {
			t.Errorf("not back: %v", all)
		}
	})
}
