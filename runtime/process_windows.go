//go:build windows

package axon

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/atakang7/axon/v2/runtime/internal/proctree"
)

type processGroup = proctree.Group

func startManagedProcess(cmd *exec.Cmd) (*processGroup, error) {
	return proctree.StartManaged(cmd)
}

func processExitNote(err *exec.ExitError) string { return "exited" }

func backgroundShellCommand(command string) *exec.Cmd { return foregroundShellCommand(command) }

func foregroundShellCommand(command string) *exec.Cmd {
	if bash := gitBash(); bash != "" {
		return exec.Command(bash, "-o", "pipefail", "-c", command) // no login shell: profile load costs ~330 ms a call
	}
	return exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-NonInteractive", "-Command", command)
}

// gitBash is Git for Windows Bash, never the legacy Windows WSL bash launcher,
// or "" when it is not installed.
func gitBash() string {
	for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramW6432"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs")} {
		path := filepath.Join(root, "Git", "bin", "bash.exe")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// persistentShell reports whether foreground commands run in Git Bash, which
// is what carrying shell state between them needs.
func persistentShell() bool { return gitBash() != "" }

// ShellName names the shell the exec tool runs commands in, so a prompt can
// tell the model which syntax to use.
func ShellName() string {
	if gitBash() != "" {
		return "Git Bash (bash syntax; Windows paths work as /c/Users/...)"
	}
	return "Windows PowerShell (PowerShell syntax, Windows paths)"
}
