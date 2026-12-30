package desk

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func answering(status int, kind, body string) *WebLookup {
	return &WebLookup{HTTP: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {kind}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}
}

// A page's own header must not swallow what follows it.
func TestAPageIsReadWhole(t *testing.T) {
	page := `<html><head><title>t</title><script>var a</script><meta name="x"></head><body>
<header class="top">Shop</header><!-- if a > b --><p>Open until nine.</p><script>track()</script><p>Closed on Sunday.</p></body></html>`
	got, err := answering(200, "text/html; charset=utf-8", page).ReadURL(context.Background(), "shop.test", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Shop", "Open until nine.", "Closed on Sunday."} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing from %q", want, got)
		}
	}
	for _, not := range []string{"track", "var a", "b -->"} {
		if strings.Contains(got, not) {
			t.Errorf("%q was read out: %q", not, got)
		}
	}
	if _, err := answering(200, "application/pdf", "%PDF-1.7 \x00\x01").ReadURL(context.Background(), "x.test/a.pdf", 0); err == nil {
		t.Error("a file that is not text was read as text")
	}
}

// "Nothing found" and "the search did not work" are different answers.
func TestARefusedSearchIsNotAnEmptyOne(t *testing.T) {
	for _, status := range []int{202, 403, 500} {
		if _, err := answering(status, "text/html", "<html>Are you a robot?</html>").Search(context.Background(), "go", 5); err == nil {
			t.Errorf("status %d looked like no results", status)
		}
	}
	hits, err := answering(200, "text/html", `<a class="result__a" href="https://a.test">A</a>
<a class="result__a" href="https://b.test">B</a><a class="result__snippet">About B</a>`).Search(context.Background(), "go", 5)
	if err != nil || len(hits) != 2 || hits[0].Snippet != "" || hits[1].Snippet != "About B" {
		t.Fatalf("a description went to the wrong result: %+v, %v", hits, err)
	}
}

// People cancel a timer by what it is for, and hear the next one first.
func TestTimersAreCancelledByName(t *testing.T) {
	tm := NewTimerManager(nil)
	defer tm.Cancel("all")
	for i, label := range []string{"Laundry", "Pasta", "Tea", "Bread", "Eggs"} {
		if _, err := tm.Set(time.Duration(10-i)*time.Hour, label); err != nil {
			t.Fatal(err)
		}
	}
	var names []string
	for _, x := range tm.List() {
		names = append(names, x.Label)
	}
	if got := strings.Join(names, " "); got != "Eggs Bread Tea Pasta Laundry" {
		t.Errorf("order: %s", got)
	}
	if n := tm.Cancel("the pasta timer"); n != 1 {
		t.Errorf("cancelled %d", n)
	}
	if n := tm.Cancel("car"); n != 0 || len(tm.List()) != 4 {
		t.Errorf("an unknown name cancelled %d", n)
	}
}

func TestDangerousCommandsNeedAYes(t *testing.T) {
	for _, bad := range []string{
		"format c:", "format D: /q", "rm -fr build", "rm -r -f build", "rm -Rf /", "rm --recursive x", "rmdir /s /q x", "del /q /s x",
		"ri x -r -fo", "Remove-Item x -Rec", "Format-Volume -DriveLetter D", "Clear-Disk 1", "mkfs.ext4 /dev/sda1",
		"dd if=/dev/zero of=/dev/sda", "git push --force", "git push -f origin main", "git clean -xfd", "reboot", "sudo poweroff",
	} {
		if !IsDestructiveCommand(bad) {
			t.Errorf("%q would run without asking", bad)
		}
	}
	for _, fine := range []string{
		"Get-Process | Format-Table Name", "Get-Date -Format HH:mm", "git status", "git push", "ls -r", "dir /s", "docker ps --format json",
		"git log --format=%h", "rm old.txt", "Get-ChildItem -Recurse", "git push origin fix-form", "systeminfo",
	} {
		if IsDestructiveCommand(fine) {
			t.Errorf("%q needs no asking", fine)
		}
	}
}

func TestLongOutputIsCutBetweenLetters(t *testing.T) {
	if got := clipOut("a" + strings.Repeat("ğ", 4000)); !utf8.ValidString(got) {
		t.Error("cut inside a letter")
	}
}

func TestALocalAddressOpensWithoutACertificate(t *testing.T) {
	for address, want := range map[string]string{
		"localhost:4322": "http://", "127.0.0.1:80/x": "http://", "192.168.1.5": "http://", "[::1]:3000": "http://",
		"tv.local/setup": "http://", "example.com": "https://", "8.8.8.8": "https://", "localhost.example.com": "https://",
	} {
		if got := schemeFor(address); got != want {
			t.Errorf("%s opens with %s", address, got)
		}
	}
}

func TestOldPicturesOfTheScreenAreRemoved(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	old, err := shotPath("")
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old, past, past); err != nil {
		t.Fatal(err)
	}
	fresh, _ := shotPath("")
	if _, err := shotPath(""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); err == nil {
		t.Error("the old one is still there")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Error("the one just taken is gone")
	}
}
