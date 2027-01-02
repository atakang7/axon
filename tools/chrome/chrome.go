// Package chrome is the program `axon chrome`: the bridge to the user's Chrome,
// an MCP server on its input and output. It installs the Node scripts this
// binary carries and runs them.
package chrome

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// bridgeEntry is the script node runs; its modules sit in mentor-bridge/ beside it.
const bridgeEntry = "mentor-bridge.cjs"

// bridge is what gets installed; a variable for tests.
var bridge fs.FS = MentorBridge

// executable resolves the running binary path (overridden in tests).
var executable = os.Executable

// Run starts the bridge and lasts as long as it does.
func Run(args []string) error {
	flags := flag.NewFlagSet("chrome", flag.ContinueOnError)
	mode := flags.String("mode", "browser", "tools to serve: browser or mentor")
	status := flags.Bool("status", false, "start the Chrome hub if needed and print its state")
	login := flags.Bool("open-login", false, "open the mentor sites in Chrome")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *mode != "browser" && *mode != "mentor" {
		return fmt.Errorf("chrome: there is no mode %q", *mode)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		return fmt.Errorf("chrome: Node is needed: %w", err)
	}
	script := findScript()
	if script == "" {
		return errors.New("chrome: the bridge script could not be installed")
	}
	nodeArgs := []string{script, "--mode=" + *mode}
	if *status {
		nodeArgs = append(nodeArgs, "--status")
	}
	if *login {
		nodeArgs = append(nodeArgs, "--open-login")
	}
	return runNode(node, nodeArgs)
}

// findScript is the script to run: AXON_BRIDGE_SCRIPT, else the copy this binary
// installs, else one already there or beside the binary. "" if there is none.
func findScript() string {
	if custom := strings.TrimSpace(os.Getenv("AXON_BRIDGE_SCRIPT")); isFile(custom) {
		return custom
	}
	if installed := install(); installed != "" {
		return installed
	}
	if dir := userDir(); dir != "" {
		if p := filepath.Join(dir, bridgeEntry); isFile(p) {
			return p
		}
	}
	if exe, err := executable(); err == nil {
		if p := filepath.Join(filepath.Dir(exe), bridgeEntry); isFile(p) {
			return p
		}
	}
	return ""
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// userDir is axon's per-user directory, or "" when the platform has none.
func userDir() string {
	dir := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "axon")
}

// install writes the embedded bridge to the user dir, so brother and council
// work without VS Code and follow the binary when it updates. It returns the
// entry script, or "" when there is nothing to install or nowhere to write. The
// entry goes last: until then the old one keeps working.
func install() string {
	if bridge == nil {
		return ""
	}
	dir := userDir()
	if dir == "" {
		dir = os.TempDir()
	}
	modules, err := fs.Glob(bridge, "mentor-bridge/*.cjs")
	if err != nil {
		return ""
	}
	for _, name := range append(modules, bridgeEntry) {
		if err := installFile(dir, name); err != nil {
			return ""
		}
	}
	return filepath.Join(dir, bridgeEntry)
}

func installFile(dir, name string) error {
	content, err := fs.ReadFile(bridge, name)
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, filepath.FromSlash(name))
	if existing, err := os.ReadFile(dst); err == nil && bytes.Equal(existing, content) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, content, 0o644)
}
