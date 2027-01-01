//go:build !windows

package sandbox

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

const seatbelt = "/usr/bin/sandbox-exec"

type osRoom struct{ bin string }

func (r *Room) openOS() error {
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat(seatbelt); err != nil {
			return fmt.Errorf("sandbox: %w", err)
		}
		r.os.bin = seatbelt
		return nil
	}
	for _, name := range []string{"bwrap", "/usr/bin/bwrap"} {
		if bin, err := exec.LookPath(name); err == nil {
			r.os.bin = bin
			return nil
		}
	}
	return fmt.Errorf("sandbox: bubblewrap (bwrap) is not installed, and tools never run without the room")
}

func (r *Room) closeOS() error { return nil }

// encloseOS puts the system's sandbox program in front of cmd.
func (r *Room) encloseOS(cmd *exec.Cmd) error {
	if cmd.Err != nil {
		return cmd.Err
	}
	args := []string{r.os.bin}
	if runtime.GOOS == "darwin" {
		args = append(args, "-p", r.seatbeltProfile())
	} else {
		args = append(args, r.bwrapArgs(cmd.Dir)...)
	}
	args = append(args, cmd.Path)
	cmd.Args = append(args, cmd.Args[1:]...)
	cmd.Path = r.os.bin
	return nil
}

// Shell is nil: the machine's usual shell works in the room.
func (r *Room) Shell(string) *exec.Cmd { return nil }

func (r *Room) bwrapArgs(dir string) []string {
	args := []string{
		"--unshare-all",
		"--die-with-parent",
		"--new-session",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
	}
	if r.cfg.Internet {
		args = append(args, "--share-net")
	}
	for _, sysDir := range []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/opt", "/run/systemd/resolve"} {
		args = append(args, "--ro-bind-try", sysDir, sysDir)
	}
	for _, g := range r.folders {
		if g.Write {
			args = append(args, "--bind", g.Path, g.Path)
		} else {
			args = append(args, "--ro-bind", g.Path, g.Path)
		}
	}
	for _, l := range r.locked {
		if _, err := os.Stat(l); err != nil {
			continue
		}
		for _, d := range r.above(l)[1:] { // the top one is mounted already
			args = append(args, "--bind", d, d)
		}
	}
	for _, l := range r.locked {
		args = append(args, "--ro-bind-try", l, l)
	}
	for _, g := range r.folders { // writable again, where a folder inside a locked one is
		for _, l := range r.locked {
			if g.Write && withinDir(g.Path, l) {
				args = append(args, "--bind", g.Path, g.Path)
			}
		}
	}
	return append(args, "--chdir", dir, "--")
}

func (r *Room) seatbeltProfile() string {
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n")
	b.WriteString("(allow process*)\n(allow signal (target same-sandbox))\n(allow sysctl-read)\n")
	b.WriteString("(allow mach-lookup)\n(deny mach-lookup (global-name \"com.apple.pasteboard.1\"))\n")
	b.WriteString("(allow file-read-metadata)\n(allow file-read* (literal \"/\"))\n")
	for _, sysDir := range []string{"/usr", "/bin", "/sbin", "/opt", "/System", "/Library", "/Applications", "/private/etc", "/private/var/db", "/private/var/select", "/dev"} {
		fmt.Fprintf(&b, "(allow file-read* (subpath %q))\n", sysDir)
	}
	b.WriteString("(allow file-write* file-ioctl (literal \"/dev/null\") (literal \"/dev/zero\") (literal \"/dev/tty\") (literal \"/dev/dtracehelper\"))\n")
	for _, g := range r.folders {
		fmt.Fprintf(&b, "(allow file-read* (subpath %q))\n", g.Path)
		if g.Write {
			fmt.Fprintf(&b, "(allow file-write* (subpath %q))\n", g.Path)
		}
	}
	for _, l := range r.locked {
		fmt.Fprintf(&b, "(deny file-write* (subpath %q))\n", l)
		for _, d := range r.above(l) {
			fmt.Fprintf(&b, "(deny file-write-unlink (literal %q))\n", d)
		}
	}
	for _, g := range r.folders {
		for _, l := range r.locked {
			if g.Write && withinDir(g.Path, l) {
				fmt.Fprintf(&b, "(allow file-write* (subpath %q))\n", g.Path)
			}
		}
	}
	if r.cfg.Internet {
		b.WriteString("(allow network*)\n(deny network-outbound (remote ip \"localhost:*\"))\n")
	}
	return b.String()
}

func envKey(name string) string { return name }

var homeEnv = []string{"HOME", "TMPDIR"}

var keepEnv = map[string]bool{"PATH": true, "TERM": true, "LANG": true, "LC_ALL": true}
