package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/coder/host/hosttest"
)

func TestWhoShowsActiveAgentsFirst(t *testing.T) {
	e := hosttest.New(t)
	dir := t.TempDir()
	f, err := os.OpenFile(filepath.Join(e.UserDir, "axon.yaml"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\nrecords:\n  dir: '" + dir + "'\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for name, l := range map[string]map[string]any{
		"a": {"app": "axon", "host": "pc", "topic": "left", "beat": now, "ended": true},
		"b": {"app": "axon", "host": "pc", "topic": "crashed", "beat": now.Add(-time.Hour)},
		"c": {"app": "axon", "host": "lab", "topic": "shop", "beat": now.Add(-time.Minute)},
	} {
		b, _ := json.Marshal(l)
		e.WriteFile(t, filepath.Join(dir, "live", "axon", l["host"].(string), name+".json"), string(b))
	}
	out, _, err := runArgs(t, "who")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?s)STATE.*\nactive +axon +lab +shop .*\ninactive .*left.*\ninactive .*crashed.*\n1 active`).MatchString(out) {
		t.Fatalf("who shows:\n%s", out)
	}
}
