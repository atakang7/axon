package feedback

import (
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

// The I of a Turkish keyboard is not the capital of its i, and people type in
// capitals. The same words have to mean the same.
func TestCapitalsMeanTheSame(t *testing.T) {
	for said, want := range map[string]string{
		"UNDO İT": "undo", "UNDO THIS": "undo", "GERİ AL": "undo", "GERI AL": "undo", "GERİ ALIR MISIN?": "undo",
		"geri alır mısın": "undo", "HAYIR, GERİ AL": "undo", "hayır geri al": "undo",
	} {
		if got := undoWords(said, false); got != want {
			t.Errorf("%q is %q, want %q", said, got, want)
		}
	}
	if a, n := severalWords("İKİSİNİ DE GERİ ALIR MISIN"); a != "undo" || n != 2 {
		t.Errorf("both in capitals is %q %d", a, n)
	}
	for _, s := range []string{"ÇALIŞMIYOR", "çalışmıyor", "SAYFA AÇILMIYOR", "HALA AYNI", "hâlâ aynı", "olmamış", "OLMAMIŞ", "AÇILMIYOR", "BOZUK", "bozulmuş", "düzelmemiş", "DÜZELMEMİŞ", "değişmemiş", "hata veriyor", "HATA VERİYOR", "İT İS BROKEN", "BUTTON DOESN'T WORK"} {
		if !soundsBroken(s) {
			t.Errorf("%q is not taken as broken", s)
		}
	}
	for _, s := range []string{"DO İT", "TRY AGAİN", "EVET", "DEVAM ET"} {
		if !control.PlainYes(s) {
			t.Errorf("%q is not a yes", s)
		}
	}
	if !control.SameName("IŞIK", "ışık") {
		t.Error("a project's name in capitals is another project")
	}
}
