package persona

import (
	"encoding/json"
	"strings"
	"testing"
)

// It never says it kept or forgot what it did not.
func TestLearnSaysOnlyWhatItDid(t *testing.T) {
	d := LoadDossier(t.TempDir())
	for _, x := range []struct{ args, did, err string }{
		{`{"category":"identity","key":"city","value":"Izmir"}`, "kept identity/city", ""},
		{`{"category":"identity","key":"city","value":" "}`, "", "nothing was kept"},
		{`{"category":"identity","key":"","value":"x"}`, "", "nothing was kept"},
		{`{"category":"identity","key":"town","remove":true}`, "", "nothing is kept under"},
		{`{"category":"identity","key":"city","remove":true}`, "forgot identity/city", ""},
		{`{`, "", "unexpected end"},
	} {
		did, err := d.Learn(json.RawMessage(x.args))
		if did != x.did || (err == nil) != (x.err == "") || err != nil && !strings.Contains(err.Error(), x.err) {
			t.Errorf("%s: %q, %v", x.args, did, err)
		}
	}
	if d.ForWork() != "" {
		t.Error("it is still known")
	}
}
