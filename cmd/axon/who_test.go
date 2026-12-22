package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

func TestWhoShowsActiveAgentsFirst(t *testing.T) {
	e := newCLIEnv(t)
	dir := t.TempDir()
	f, err := os.OpenFile(filepath.Join(e.userDir, "axon.yaml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\nrecords:\n  dir: '" + dir + "'\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for name, l := range map[string]liveEntry{
		"a": {App: "axon", Host: "pc", Topic: "left", Beat: now, Ended: true},
		"b": {App: "axon", Host: "pc", Topic: "crashed", Beat: now.Add(-time.Hour)},
		"c": {App: "axon", Host: "lab", Topic: "shop", Beat: now.Add(-time.Minute)},
	} {
		b, _ := json.Marshal(l)
		e.writeFile(t, filepath.Join(dir, "live", "axon", l.Host, name+".json"), string(b))
	}
	out, _, err := runArgs(t, "who")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?s)STATE.*\nactive +axon +lab +shop .*\ninactive .*left.*\ninactive .*crashed.*\n1 active`).MatchString(out) {
		t.Fatalf("who shows:\n%s", out)
	}
}
