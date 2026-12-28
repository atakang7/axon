package settings

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf16"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// The credentials file: KEY=VALUE per line, # comments, blank lines ignored,
// an optional `export`, and optional quotes around the value. It is
// deliberately not a shell — no command substitution, no interpolation between
// entries — because a credentials file that can execute is one that can be
// weaponised. This is the one place that reads or writes it.

// Secret is the value kept under name on this computer: from the credentials
// file, else from the environment. Empty when there is none.
func Secret(name string) string {
	kept, _ := readEnvFile(EnvPath())
	v, _ := lookup(kept, name)
	return v
}

// SaveSecret keeps value under name in the credentials file at path, and
// leaves the rest of the file alone.
func SaveSecret(path, name, value string) error {
	old, err := atomicfile.Read(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(plain(old), "\r\n"), "\n") {
		if key, _, ok := parseEnvLine(line); (!ok || key != name) && (line != "" || len(lines) > 0) {
			lines = append(lines, line)
		}
	}
	lines = append(lines, name+"="+value)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

// lookup finds name in the credentials, else in the environment, so a CI
// runner that injects secrets as real variables works without a file.
func lookup(kept map[string]string, name string) (value string, ok bool) {
	value, ok = kept[name]
	if value == "" {
		if v := String(name); v != "" {
			return v, true
		}
	}
	return value, ok
}

func readEnvFile(path string) (map[string]string, error) {
	data, err := atomicfile.Read(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%w at %s\n\nCreate it with your API key, e.g.\n\n    OPENROUTER_API_KEY=sk-or-...\n\nSee %s",
			ErrMissingEnv, path, DocsURL)
	}
	if err != nil {
		return nil, fmt.Errorf("axon: read %s: %w", path, err)
	}
	secrets := map[string]string{}
	for i, line := range strings.Split(plain(data), "\n") {
		key, value, ok := parseEnvLine(line)
		if !ok {
			continue
		}
		if key == "" {
			return nil, fmt.Errorf("%w: %s:%d has a value with no name", ErrInvalidConfig, path, i+1)
		}
		secrets[key] = value
	}
	return secrets, nil
}

// plain is a text file without what Windows adds: Notepad's hidden mark at the
// start, or the two bytes a letter that PowerShell's `echo >` writes.
func plain(data []byte) string {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		order = binary.LittleEndian
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		order = binary.BigEndian
	default:
		return strings.TrimPrefix(string(data), "\ufeff")
	}
	var units []uint16
	for rest := data[2:]; len(rest) >= 2; rest = rest[2:] {
		units = append(units, order.Uint16(rest))
	}
	return string(utf16.Decode(units))
}

// parseEnvLine splits one line, reporting false for blanks and comments.
func parseEnvLine(line string) (key, value string, ok bool) {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "#") {
		return "", "", false
	}
	key, value, ok = strings.Cut(line, "=")
	if !ok {
		return "", "", false
	}
	key = strings.TrimSpace(key)
	if rest, found := strings.CutPrefix(key, "export"); found && strings.TrimLeftFunc(rest, unicode.IsSpace) != rest {
		key = strings.TrimSpace(rest)
	}
	return key, envValue(strings.TrimSpace(value)), true
}

// envValue is the value without the quotes around it or the note after it. A
// note starts with a # after a space: a # inside a key belongs to the key.
func envValue(v string) string {
	if v == "" {
		return v
	}
	if q := v[0]; q == '"' || q == '\'' {
		for end := 1; end < len(v); end++ {
			if after := strings.TrimSpace(v[end+1:]); v[end] == q && (after == "" || after[0] == '#') {
				return v[1:end]
			}
		}
	}
	for i := 1; i < len(v); i++ {
		if v[i] == '#' && (v[i-1] == ' ' || v[i-1] == '\t') {
			return strings.TrimSpace(v[:i])
		}
	}
	if v[0] == '#' {
		return ""
	}
	return v
}
