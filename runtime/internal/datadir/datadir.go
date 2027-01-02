// Package datadir says where axon keeps its state when no config does.
package datadir

import (
	"os"
	"path/filepath"
	"strings"
)

// Home is the user's home directory, or the working directory when the
// system names none.
func Home() string {
	if home, _ := os.UserHomeDir(); home != "" {
		return home
	}

	if wd, err := os.Getwd(); err == nil {
		return wd
	}

	return "."
}

// Default follows the XDG convention so state lands somewhere a user's
// tooling already knows to back up or ignore.
func Default() string {
	if dir := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dir != "" {
		return filepath.Join(dir, "agent")
	}

	return filepath.Join(Home(), ".local", "share", "agent")
}

// Config is the folder of axon's configuration files, following XDG too.
func Config() string {
	dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if dir == "" {
		dir = filepath.Join(Home(), ".config")
	}
	return filepath.Join(dir, "axon")
}

// Credentials is the credentials file: $AXON_ENV, else beside the config.
//
// It defaults next to axon.yaml rather than to the working directory so that
// moving between projects cannot silently change which credentials are used.
func Credentials() string {
	if path := strings.TrimSpace(os.Getenv("AXON_ENV")); path != "" {
		return path
	}
	return filepath.Join(Config(), ".env")
}

// Voice is the folder agents and `axon voice` find each other in.
func Voice() string { return filepath.Join(filepath.Dir(Credentials()), "voice") }
