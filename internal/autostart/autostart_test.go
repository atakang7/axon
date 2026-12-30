package autostart

import (
	"encoding/xml"
	"io"
	"strings"
	"testing"
)

func TestAutostartFilesKeepOddPathsWhole(t *testing.T) {
	cmd := []string{`/home/a b/100%/ax"on`, "env", `$HOME\x`, "<&>"}
	unit := systemdService(cmd)
	if want := `ExecStart="/home/a b/100%%/ax\"on" "env" "$$HOME\\x" "<&>"` + "\n"; !strings.Contains(unit, want) {
		t.Errorf("systemd unit:\n%s\nwant %s", unit, want)
	}

	var got []string
	dec := xml.NewDecoder(strings.NewReader(launchAgent(cmd)))
	for in := false; ; {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch e := tok.(type) {
		case xml.StartElement:
			in = in || e.Name.Local == "array"
			if in && e.Name.Local == "string" {
				var s string
				if err := dec.DecodeElement(&s, &e); err != nil {
					t.Fatal(err)
				}
				got = append(got, s)
			}
		case xml.EndElement:
			in = in && e.Name.Local != "array"
		}
	}
	if strings.Join(got, "|") != strings.Join(cmd, "|") {
		t.Errorf("launch agent runs %q, want %q", got, cmd)
	}
}
