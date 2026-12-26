package desk

import "testing"

// A window is found however its name is typed: in capitals, or on a keyboard
// that has no ı.
func TestAWindowIsFoundInAnyCapitals(t *testing.T) {
	list := []WindowInfo{{Handle: 1, Title: "Mail"}, {Handle: 2, Title: "Toplantı notları"}, {Handle: 3, Title: "SPOTIFY"}}
	for q, want := range map[string]uintptr{"TOPLANTI": 2, "toplanti": 2, "TOPLANTI NOTLARI": 2, "SPOTİFY": 3, "spotify": 3, "MAİL": 1} {
		if w, err := windowToClose(list, q); err != nil || uintptr(w.Handle) != want {
			t.Errorf("%q is %+v %v", q, w, err)
		}
	}
	twins := []WindowInfo{{Handle: 1, Title: "Işık"}, {Handle: 2, Title: "IŞIK"}}
	if w, err := windowToClose(twins, "ışık"); err == nil {
		t.Errorf("one of two alike would close: %+v", w)
	}
}
