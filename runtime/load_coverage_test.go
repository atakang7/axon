package axon

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadUsesTheStandardPaths(t *testing.T) {
	cfg, env := workspace(t, minimalConfig, "OPENROUTER_API_KEY=k\n")
	t.Setenv("AXON_CONFIG", cfg)
	t.Setenv("AXON_ENV", env)
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AXON_CONFIG", "")
	t.Setenv("AXON_ENV", "")
	t.Setenv("XDG_CONFIG_HOME", "X")
	if ConfigPath() != filepath.Join("X", "axon", "axon.yaml") || EnvPath() != filepath.Join("X", "axon", ".env") {
		t.Error("xdg")
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	if !strings.HasSuffix(ConfigPath(), filepath.Join(".config", "axon", "axon.yaml")) {
		t.Error(ConfigPath())
	}
}

func TestLoadFromRejects(t *testing.T) {
	dir := t.TempDir()
	for name, c := range map[string]struct{ cfg, env string }{
		"no providers":   {"retry:\n  max_attempts: 2\n", "A=1\n"},
		"no base_url":    {"providers:\n  p:\n    models:\n      m:\n", "A=1\n"},
		"no models":      {"providers:\n  p:\n    base_url: http://h\n", "A=1\n"},
		"neg context":    {minimalConfig + "model:\n  context_limit: -5\n", "OPENROUTER_API_KEY=k\n"},
		"bad mode":       {minimalConfig + "pruner:\n  mode: nope\n", "OPENROUTER_API_KEY=k\n"},
		"bad url secret": {"providers:\n  p:\n    base_url: ${NOPE_URL_X}\n    models:\n      m:\n", "A=1\n"},
		"nameless env":   {minimalConfig, "=v\n"},
	} {
		cfg, env := workspace(t, c.cfg, c.env)
		_, err := LoadFrom(cfg, env)
		if err == nil {
			t.Errorf("%s: want error", name)
			continue
		}
		if name == "bad mode" && !strings.Contains(err.Error(), string(PruneModes[0])) {
			t.Errorf("modes listed: %v", err)
		}
	}
	// a directory where a file belongs is a read error, not a missing file
	if _, err := LoadFrom(filepath.Join(dir, "c"), dir); err == nil || errors.Is(err, ErrMissingEnv) {
		t.Errorf("env dir: %v", err)
	}
	_, env := workspace(t, "", "A=1\n")
	if _, err := LoadFrom(dir, env); err == nil || errors.Is(err, ErrMissingConfig) {
		t.Errorf("config dir: %v", err)
	}
	long := filepath.Join(dir, "long.env")
	os.WriteFile(long, []byte("A="+strings.Repeat("x", 70000)+"\n"), 0o600)
	if _, err := readEnvFile(long); err == nil {
		t.Error("a line over the scanner limit")
	}
}

func TestExpandAndReadVarName(t *testing.T) {
	t.Setenv("AXON_T_ENV", "fromenv")
	for in, want := range map[string]string{
		"a$":             "a$",
		"$ x":            "$ x",
		"${unclosed":     "${unclosed",
		"$AXON_T_ENV/v1": "fromenv/v1",
		"${S}-$S":        "s-s",
	} {
		if got, err := expand(in, map[string]string{"S": "s"}); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	if quoteJSON(`a"b\c`) != `"a\"b\\c"` {
		t.Error(quoteJSON(`a"b\c`))
	}
}

func TestReadEnvFileOpenError(t *testing.T) {
	_, env := workspace(t, "", "A=1\n")
	lockExclusive(t, env)
	if _, err := readEnvFile(env); err == nil || errors.Is(err, ErrMissingEnv) {
		t.Errorf("locked: %v", err)
	}
}
