package settings

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"gopkg.in/yaml.v3"
)

// What the part promises everyone who asks it for the user's choices.

// utf16le is how Windows' older PowerShell writes what is sent to a file.
func utf16le(s string) string {
	b := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(s)) {
		b = binary.LittleEndian.AppendUint16(b, u)
	}
	return string(b)
}

func TestTheKeyIsFoundHoweverTheFileWasWritten(t *testing.T) {
	t.Setenv("OPENROUTER_API_KEY", "")
	const line = "OPENROUTER_API_KEY=sk-1\n"
	for name, body := range map[string]string{
		"plain":                    line,
		"Notepad's hidden mark":    "\ufeff" + line,
		"PowerShell's echo":        utf16le("OPENROUTER_API_KEY=sk-1\r\n"),
		"a note after it":          "OPENROUTER_API_KEY=sk-1 # my key\n",
		"a note after quotes":      `OPENROUTER_API_KEY="sk-1" # my key` + "\n",
		"a tab after export":       "export\tOPENROUTER_API_KEY=sk-1\n",
		"spaces after export":      "export   OPENROUTER_API_KEY = 'sk-1'\n",
		"no end of line":           "OPENROUTER_API_KEY=sk-1",
		"a very long line next to": "OTHER=" + strings.Repeat("x", 100_000) + "\n" + line,
	} {
		cfg, env := workspace(t, minimalConfig, body)
		s, err := LoadFrom(cfg, env)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		for _, p := range s.Providers {
			if p.APIKey != "sk-1" {
				t.Errorf("%s: key %q", name, p.APIKey)
			}
		}
	}
}

func TestAMarkInsideAKeyIsPartOfIt(t *testing.T) {
	cfg, env := workspace(t, minimalConfig, "OPENROUTER_API_KEY=sk#1\n")
	s, err := LoadFrom(cfg, env)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range s.Providers {
		if p.APIKey != "sk#1" {
			t.Errorf("key %q", p.APIKey)
		}
	}
}

// Quotes, notes and marks in every order people write them.
func TestWhatStandsAfterTheName(t *testing.T) {
	for in, want := range map[string]string{
		``: ``, `#`: ``, `# note`: ``, `"`: `"`, `'a`: `'a`, `""`: ``, `"a b "`: `a b `,
		`"a # b"`: `a # b`, `"a" # "b"`: `a`, `"a"b"`: `a"b`, `'a"' # x`: `a"`, "a	# x": `a`, `a=b==`: `a=b==`,
	} {
		if _, got, ok := parseEnvLine("K = " + in); !ok || got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
	if k, _, _ := parseEnvLine("exported=1"); k != "exported" {
		t.Errorf("name %q", k)
	}
}

// A new key goes into the file the user has, whatever wrote it, and is found.
func TestASavedSecretIsFoundAndTheRestStays(t *testing.T) {
	t.Setenv("K", "")
	for name, before := range map[string]string{
		"none": "", "plain": "OTHER=1\nK=old\n", "Notepad": "\ufeffK=old\r\nOTHER=1\r\n", "PowerShell": utf16le("OTHER=1\r\nexport K=old\r\n"),
	} {
		at := filepath.Join(t.TempDir(), "axon", ".env")
		t.Setenv("AXON_ENV", at)
		if before != "" {
			if err := os.MkdirAll(filepath.Dir(at), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(at, []byte(before), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := SaveSecret(at, "K", "new"); err != nil {
			t.Fatal(err)
		}
		if got := Secret("K"); got != "new" {
			t.Errorf("%s: %q", name, got)
		}
		if got := Secret("OTHER"); before != "" && got != "1" {
			t.Errorf("%s: the other one is %q", name, got)
		}
		if data, _ := os.ReadFile(at); strings.Contains(string(data), "old") {
			t.Errorf("%s: the old one stayed: %q", name, data)
		}
	}
}

func TestAnEmptySecretGivesWayToTheEnvironment(t *testing.T) {
	cfg, env := workspace(t, minimalConfig, "OPENROUTER_API_KEY=\n")
	t.Setenv("OPENROUTER_API_KEY", "real")
	s, err := LoadFrom(cfg, env)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range s.Providers {
		if p.APIKey != "real" {
			t.Errorf("key %q", p.APIKey)
		}
	}
}

func TestAMissingKeyNamesTheFileThatWasRead(t *testing.T) {
	cfg, env := workspace(t, minimalConfig, "OTHER=1\n")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("AXON_ENV", filepath.Join(t.TempDir(), "elsewhere"))
	if _, err := LoadFrom(cfg, env); err == nil || !strings.Contains(err.Error(), env) || strings.Contains(err.Error(), "elsewhere") {
		t.Errorf("got %v, want %s named", err, env)
	}
}

func TestATimeOrSizeTooBigToKeepIsRefused(t *testing.T) {
	for _, raw := range []string{"1e300", "9999999999999"} {
		var d Duration
		if err := yaml.Unmarshal([]byte(raw), &d); err == nil {
			t.Errorf("%s seconds became %v", raw, d)
		}
	}
	for _, raw := range []string{"1e300KB", "99999999999GB", "8589934592GiB"} {
		var b Bytes
		if err := yaml.Unmarshal([]byte(raw), &b); err == nil {
			t.Errorf("%s became %d", raw, b)
		}
	}
}

func TestARouteIsSentAsWritten(t *testing.T) {
	for _, only := range []bool{true, false} {
		for _, route := range []string{"plain", `a"b\c`, "a\tb\x01"} {
			var hint struct {
				Only, Order []string
				Fallbacks   *bool `json:"allow_fallbacks"`
			}
			if err := json.Unmarshal(routeJSON(route, only), &hint); err != nil {
				t.Errorf("%q: %v", route, err)
				continue
			}
			got := append(hint.Only, hint.Order...)
			if len(got) != 1 || got[0] != route || hint.Fallbacks == nil || *hint.Fallbacks == only || (len(hint.Only) == 1) != only {
				t.Errorf("%q only=%v: %+v", route, only, hint)
			}
		}
	}
}

// Everyone gets settings of their own: what one changes, no other sees.
func TestOneUsersChangeReachesNoOther(t *testing.T) {
	one, two := DefaultSettings(), DefaultSettings()
	was, _ := json.Marshal(two)
	scribble(t, &one)
	if now, _ := json.Marshal(two); string(now) != string(was) {
		t.Errorf("the defaults changed for others:\n%s\n%s", was, now)
	}

	cfg, env := workspace(t, minimalConfig, "OPENROUTER_API_KEY=k\n")
	from, err := LoadFrom(cfg, env)
	if err != nil {
		t.Fatal(err)
	}
	was, _ = json.Marshal(from)
	for name := range from.Providers {
		for model := range from.Providers[name].Models {
			routed := from.WithRoute(name, model, "elsewhere")
			scribble(t, &routed)
		}
	}
	filled := from.WithDefaults()
	scribble(t, &filled)
	if now, _ := json.Marshal(from); string(now) != string(was) {
		t.Errorf("a copy's change came back:\n%s\n%s", was, now)
	}
}

// scribble writes over everything a pointer or a map leads to.
func scribble(t *testing.T, s *Settings) {
	t.Helper()
	if s.Model.ContextLimit != nil {
		*s.Model.ContextLimit = 7
	}
	for name, e := range s.Providers {
		for m := range e.Models {
			e.Models[m] = ModelOptions{Route: "scribbled"}
		}
		e.BaseURL = "scribbled"
		s.Providers[name] = e
	}
	for i := range s.Retry.OnStatus {
		s.Retry.OnStatus[i] = 7
	}
}

// Whatever is in the two files: settings that work, or an error that says
// which file to look at. Never a crash.
func FuzzWhateverTheFilesHold(f *testing.F) {
	f.Add([]byte(minimalConfig), []byte("OPENROUTER_API_KEY=k\n"))
	f.Add([]byte(utf16le(minimalConfig)), []byte(utf16le("OPENROUTER_API_KEY=k\n")))
	f.Add([]byte(minimalConfig+"retry:\n  max_delay: 1e300\n"), []byte("export A='b' # c\n=x"))
	f.Add([]byte("providers: &a\n  p: *a\n"), []byte("\xff\xfe\x00"))
	f.Add([]byte("---\n---\n"), []byte("A"))
	f.Fuzz(func(t *testing.T, config, env []byte) {
		dir := t.TempDir()
		at, keys := filepath.Join(dir, "axon.yaml"), filepath.Join(dir, ".env")
		if os.WriteFile(at, config, 0o600) != nil || os.WriteFile(keys, env, 0o600) != nil {
			t.Skip()
		}
		s, err := LoadFrom(at, keys)
		if err != nil {
			if !strings.Contains(err.Error(), at) && !strings.Contains(err.Error(), keys) {
				t.Fatalf("no file named: %v", err)
			}
			return
		}
		if l := s.Tools.Limits(); l.ExecTimeout < 0 || l.ExecOutputBytes < 0 || l.SearchTimeout < 0 || l.SearchOutputBytes < 0 {
			t.Fatalf("limits below nothing: %+v", l)
		}
		for name, e := range s.Providers {
			for m := range e.Models {
				if p, err := s.Provider(name, m); err == nil && len(p.Extra) > 0 && !json.Valid(p.Extra) {
					t.Fatalf("broken route %q", p.Extra)
				} else if err != nil && !errors.Is(err, ErrPolicy) {
					t.Fatalf("loaded, yet unusable: %v", err)
				}
			}
		}
	})
}
