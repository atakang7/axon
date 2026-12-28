package home

import (
	"path/filepath"
	"testing"
)

func TestWhereThingsAre(t *testing.T) {
	at := t.TempDir()
	t.Setenv("HOME", at)
	t.Setenv("USERPROFILE", at)
	t.Setenv("XDG_CONFIG_HOME", "")
	if Dir() != at || Config() != filepath.Join(at, ".config") {
		t.Errorf("home %s, config %s", Dir(), Config())
	}
	t.Setenv("XDG_CONFIG_HOME", at+"\n")
	if Config() != at {
		t.Errorf("config %q", Config())
	}
}
