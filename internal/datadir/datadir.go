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
