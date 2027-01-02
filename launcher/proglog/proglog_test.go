package proglog

import (
	"os"
	"strings"
	"testing"
)

const secret = "sk-thisisnotarealkey1234567890"

func clean(s string) string { return strings.ReplaceAll(s, secret, "[secret]") }

// cacheAt has the logs in a folder of the test.
func cacheAt(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, v := range []string{"LOCALAPPDATA", "XDG_CACHE_HOME", "HOME"} {
		t.Setenv(v, dir)
	}
}

// says is one start of the daemon that says words.
func says(t *testing.T, words ...string) {
	t.Helper()
	w, err := Open("daemon", clean)
	if err != nil {
		t.Fatal(err)
	}
	defer w.(*file).f.Close()
	for _, s := range words {
		if _, err := w.Write([]byte(s + "\n")); err != nil {
			t.Fatal(err)
		}
	}
}

func read(t *testing.T) string {
	t.Helper()
	path, err := Path("daemon")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestWhatItSaidCanBeReadAfterTheNextStart(t *testing.T) {
	cacheAt(t)
	says(t, "panic: no luck with "+secret)
	says(t, "the last words, key "+secret)
	got := read(t)
	if strings.Contains(got, secret) || strings.Count(got, "[secret]") != 2 ||
		!strings.Contains(got, "no luck") || !strings.Contains(got, "the last words") {
		t.Errorf("the log:\n%s", got)
	}
}

// A log that could hold secrets is worse than none.
func TestNothingIsWrittenWithoutACleaner(t *testing.T) {
	cacheAt(t)
	if _, err := Open("daemon", nil); err == nil {
		t.Fatal("opened")
	}
}

func TestTheLogStaysSmall(t *testing.T) {
	cacheAt(t)
	many := make([]string, 40_000) // four times what fits
	for i := range many {
		many[i] = strings.Repeat("trouble ", 12)
	}
	says(t, many...)
	says(t, "the last words")
	got := read(t)
	if len(got) > limit || len(got) < limit/4 {
		t.Errorf("the log has %d bytes, the limit is %d", len(got), limit)
	}
	if !strings.Contains(got, "the last words") {
		t.Error("the newest line is gone")
	}
	if first, _, _ := strings.Cut(got, "\n"); first != strings.Repeat("trouble ", 12) {
		t.Errorf("it starts in the middle of a line: %q", first)
	}
}

func TestShowSaysWhereEachLogIs(t *testing.T) {
	cacheAt(t)
	says(t, "the last words")
	var out strings.Builder
	if err := Show(&out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"== daemon", "daemon.log", "the last words", "== voice", "nothing yet"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in\n%s", want, out.String())
		}
	}
}
