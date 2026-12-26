package persona

import "testing"

func TestAPastTalkIsFoundInAnyCapitals(t *testing.T) {
	j := LoadJournal(t.TempDir())
	if err := j.Append(JournalEntry{Summary: "Toplantı salıya alındı"}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"TOPLANTI", "toplanti", "SALIYA"} {
		if got := j.Search(q, 3); len(got) != 1 {
			t.Errorf("%q finds %d", q, len(got))
		}
	}
}
