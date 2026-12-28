// Package home is where the user's things are on this machine, and what the
// environment says.
package home

import (
	"os"
	"path/filepath"
	"strings"
)

// Env is an environment variable, trimmed: a newline from a shell export would
// otherwise become part of a path.
func Env(key string) string { return strings.TrimSpace(os.Getenv(key)) }

// Dir is the user's home folder.
func Dir() string {
	if home, _ := os.UserHomeDir(); home != "" {
		return home
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

// Config is where programs keep what the user chose.
func Config() string {
	if dir := Env("XDG_CONFIG_HOME"); dir != "" {
		return dir
	}
	return filepath.Join(Dir(), ".config")
}
