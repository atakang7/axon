package main

// env_autostart.go: start `axon env` (and `axon voice`) at login with each OS's
// own mechanism, all without admin rights.
//
//	windows  HKCU Run key, through a headless console (no window)
//	darwin   a LaunchAgent in ~/Library/LaunchAgents
//	linux    a systemd user unit in ~/.config/systemd/user

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	runKey      = `HKCU\Software\Microsoft\Windows\CurrentVersion\Run`
	runValue    = "axon-env"
	launchLabel = "com.atakang7.axon-env"
	systemdUnit = "axon-env.service"
)

type autostartSpec struct {
	RunValue    string // Windows HKCU Run value name
	LaunchLabel string // macOS LaunchAgent label
	SystemdUnit string // Linux systemd user unit filename
	Description string // human description for systemd
}

var (
	envAutostartSpec = autostartSpec{
		RunValue:    runValue,
		LaunchLabel: launchLabel,
		SystemdUnit: systemdUnit,
		Description: "axon env daemon",
	}
	voiceAutostartSpec = autostartSpec{
		RunValue:    "axon-voice",
		LaunchLabel: "com.atakang7.axon-voice",
		SystemdUnit: "axon-voice.service",
		Description: "axon voice daemon",
	}
)

// autostartInstall registers cmd to run at login and starts it now. It
// returns where the registration lives, for the user to see.
func autostartInstall(cmd []string) (string, error) {
	return autostartInstallSpec(envAutostartSpec, cmd, true)
}

func autostartInstallSpec(spec autostartSpec, cmd []string, startNow bool) (string, error) {
	switch runtime.GOOS {
	case "windows":
		line := `conhost.exe --headless ` + winQuote(cmd)
		if err := runOS("reg", "add", runKey, "/v", spec.RunValue, "/t", "REG_SZ", "/d", line, "/f"); err != nil {
			return "", fmt.Errorf("%s install: could not add the login entry: %w", spec.RunValue, err)
		}
		if startNow {
			// Started directly, not through conhost: conhost --headless exits at
			// once when its input and output lead nowhere, as they do here.
			if err := startDetached(cmd); err != nil {
				return "", fmt.Errorf("%s install: registered for login, but could not start it now: %w", spec.RunValue, err)
			}
		}
		return runKey + `\` + spec.RunValue, nil
	case "darwin":
		path := filepath.Join(home(), "Library", "LaunchAgents", spec.LaunchLabel+".plist")
		if err := writeFile(path, launchAgentWith(spec.LaunchLabel, cmd)); err != nil {
			return "", err
		}
		_ = runOS("launchctl", "unload", path)
		if err := runOS("launchctl", "load", "-w", path); err != nil {
			return "", fmt.Errorf("%s install: wrote %s, but launchctl could not load it: %w", spec.RunValue, path, err)
		}
		return path, nil
	case "linux":
		if _, err := exec.LookPath("systemctl"); err != nil {
			return "", fmt.Errorf("%s install: no systemd here (a container?)", spec.RunValue)
		}
		path := filepath.Join(home(), ".config", "systemd", "user", spec.SystemdUnit)
		if err := writeFile(path, systemdServiceWith(spec.Description, cmd)); err != nil {
			return "", err
		}
		if err := runOS("systemctl", "--user", "daemon-reload"); err != nil {
			return "", fmt.Errorf("%s install: no systemd user session (%w)", spec.RunValue, err)
		}
		if err := runOS("systemctl", "--user", "enable", "--now", spec.SystemdUnit); err != nil {
			return "", fmt.Errorf("%s install: wrote %s, but systemd could not start it: %w", spec.RunValue, path, err)
		}
		return path, nil
	}
	return "", fmt.Errorf("%s install: %s is not supported", spec.RunValue, runtime.GOOS)
}

// autostartRemove undoes autostartInstall. os.ErrNotExist means there was
// nothing to remove.
func autostartRemove() (string, error) {
	return autostartRemoveSpec(envAutostartSpec)
}

func autostartRemoveSpec(spec autostartSpec) (string, error) {
	switch runtime.GOOS {
	case "windows":
		if runOS("reg", "query", runKey, "/v", spec.RunValue) != nil {
			return "", os.ErrNotExist
		}
		if err := runOS("reg", "delete", runKey, "/v", spec.RunValue, "/f"); err != nil {
			return "", fmt.Errorf("%s uninstall: %w", spec.RunValue, err)
		}
		return runKey + `\` + spec.RunValue, nil
	case "darwin":
		path := filepath.Join(home(), "Library", "LaunchAgents", spec.LaunchLabel+".plist")
		if _, err := os.Stat(path); err != nil {
			return "", os.ErrNotExist
		}
		_ = runOS("launchctl", "unload", "-w", path)
		return path, os.Remove(path)
	case "linux":
		path := filepath.Join(home(), ".config", "systemd", "user", spec.SystemdUnit)
		if _, err := os.Stat(path); err != nil {
			return "", os.ErrNotExist
		}
		_ = runOS("systemctl", "--user", "disable", "--now", spec.SystemdUnit)
		return path, os.Remove(path)
	}
	return "", os.ErrNotExist
}

func launchAgent(cmd []string) string { return launchAgentWith(launchLabel, cmd) }

func launchAgentWith(label string, cmd []string) string {
	var args strings.Builder
	for _, a := range cmd {
		fmt.Fprintf(&args, "    <string>%s</string>\n", xmlEscape(a))
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>` + label + `</string>
  <key>ProgramArguments</key>
  <array>
` + args.String() + `  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
</dict>
</plist>
`
}

func systemdService(cmd []string) string { return systemdServiceWith("axon env daemon", cmd) }

func systemdServiceWith(desc string, cmd []string) string {
	// systemd reads \ and " as quoting, % as a specifier and, after the
	// program itself, $ as a variable.
	esc := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`)
	quoted := make([]string, len(cmd))
	for i, a := range cmd {
		a = esc.Replace(a)
		if i > 0 {
			a = strings.ReplaceAll(a, `$`, `$$`)
		}
		quoted[i] = `"` + a + `"`
	}
	return "[Unit]\nDescription=" + desc + "\n\n[Service]\nExecStart=" + strings.Join(quoted, " ") +
		"\nRestart=always\nRestartSec=1\n\n[Install]\nWantedBy=default.target\n"
}

func winQuote(cmd []string) string {
	q := make([]string, len(cmd))
	for i, a := range cmd {
		q[i] = `"` + a + `"`
	}
	return strings.Join(q, " ")
}

func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(s)
}

func writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("axon env install: %w", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return fmt.Errorf("axon env install: %w", err)
	}
	return nil
}

func runOS(name string, args ...string) error {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%s: %s", name, msg)
		}
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func home() string {
	h, _ := os.UserHomeDir()
	return h
}

// startDetached starts cmd so it outlives this process.
func startDetached(cmd []string) error {
	start := exec.Command(cmd[0], cmd[1:]...)
	detach(start)
	if err := start.Start(); err != nil {
		// the job this runs in may forbid breaking away; start it detached anyway
		start = exec.Command(cmd[0], cmd[1:]...)
		detachNoBreakaway(start)
		if err := start.Start(); err != nil {
			return err
		}
	}
	return start.Process.Release()
}
