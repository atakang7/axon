package main

import "testing"

func TestParseRunLine(t *testing.T) {
	out := "\r\nHKEY_CURRENT_USER\\Software\\Microsoft\\Windows\\CurrentVersion\\Run\r\n    axon-env    REG_SZ    conhost.exe --headless \"C:\\a b\\axon.exe\" \"env\" \"-name\" \"pc\" \"-folder\" \"C:\\p\"\r\n"
	cmd, ok := parseRunLine(out)
	want := []string{`C:\a b\axon.exe`, "env", "-name", "pc", "-folder", `C:\p`}
	if !ok || len(cmd) != len(want) {
		t.Fatalf("got %q %v", cmd, ok)
	}
	for i := range want {
		if cmd[i] != want[i] {
			t.Fatalf("arg %d: %q want %q", i, cmd[i], want[i])
		}
	}
	if _, ok := parseRunLine("nothing"); ok {
		t.Fatal("parsed garbage")
	}
}
