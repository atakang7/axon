package feedback

import (
	"context"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

func TestAFalseDoneIsCountedOnceAndBecomesACheck(t *testing.T) {
	ctx := context.Background()
	work, _ := shopAndBlog(t)
	work.cards[1].VerifyStatus = "pass"
	shop, blog := work.cards[1], work.cards[0]
	blog.VerifyStatus = "unverified"
	r := New(work)
	r.Tally = &Tally{File: filepath.Join(t.TempDir(), "trust.json")}
	srv := httptest.NewServer(r)
	defer srv.Close()
	c := Client{BaseURL: srv.URL}

	r.Claim(r.Tell(blog).ID) // told as not checked: that is no promise
	if _, err := r.Say(ctx, Words{Text: "it doesn't work"}); err != nil || strings.Contains(work.replies[0].Text, "[From Axon") {
		t.Fatalf("%v %+v", err, work.replies)
	}
	r.Claim(r.Tell(shop).ID)
	if got, _ := r.Say(ctx, Words{Text: "darker please", CardID: "card-1"}); got.Line != "On it." {
		t.Errorf("a wish was taken for a complaint: %q", got.Line)
	}
	for range 2 {
		got, err := r.Say(ctx, Words{Text: "the button still doesn't work", CardID: "card-1"})
		if err != nil || !strings.Contains(got.Line, "it wasn't") {
			t.Fatalf("%q %v", got.Line, err)
		}
	}
	if last := work.replies[len(work.replies)-1].Text; !strings.HasPrefix(last, "the button still") || !strings.Contains(last, "add a check") {
		t.Errorf("the maker got %q", last)
	}
	got, err := c.Trust(ctx)
	if err != nil || got.Done != 1 || got.Wrong != 1 || got.Undone != 0 || got.Latest[0].Found != "the button still doesn't work" {
		t.Errorf("%+v %v", got, err)
	}
	var none *Tally // nobody has to count
	none.told(control.WorkCard{VerifyStatus: "pass"})
	none.wrong(shop, "x")
}

func TestABrokenResultIsNotAWish(t *testing.T) {
	for s, want := range map[string]bool{
		"it doesn't work": true, "It doesnt open": true, "still broken": true, "it crashes on start": true, "nothing changed": true,
		"I get an error": true, "çalışmıyor": true, "Buton hala aynı": true, "it's broken": true,
		"make it darker": false, "add an error message": false, "I don't like the font": false, "work on the header": false,
		"show broken links in red": false, "I still want tags": false, "": false,
	} {
		if soundsBroken(s) != want {
			t.Errorf("soundsBroken(%q) = %v", s, !want)
		}
	}
}
