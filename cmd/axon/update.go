package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/atakang7/axon/v2/internal/config"
	"github.com/atakang7/axon/v2/internal/update"
)

const (
	justUpdatedEnv    = "AXON_JUST_UPDATED"
	autoAskWait       = 500 * time.Millisecond // for the answer whether there is a newer release
	autoUpdateWait    = 3 * time.Second        // for getting it, once there is
	releaseCheckEvery = time.Minute
	updateWait        = 30 * time.Minute // for a release over a slow line; one that stands still ends sooner
)

// executable is os.Executable; a variable so tests update a temp binary,
// never the one running them.
var executable = os.Executable

// startAutoUpdate runs a non-blocking background check for a newer stable release.
// If found, it is put in place and axon restarts into it.
func startAutoUpdate() {
	if os.Getenv("AXON_NO_AUTO_UPDATE") == "1" {
		return
	}
	if version == "dev" && os.Getenv("AXON_AUTO_UPDATE_DEV") != "1" {
		return
	}
	exe, err := executable()
	if err != nil || exe == "" {
		return
	}
	updated := os.Getenv(justUpdatedEnv) == "1" // this start is the restart into an update
	_ = os.Unsetenv(justUpdatedEnv)
	if updated || update.Held(exe) == update.Plain(version) {
		return
	}
	// Checked on every start. The question alone may hold it up for no more
	// than autoAskWait. If there is a newer release, getting it has
	// autoUpdateWait, and axon restarts into it right away.
	// A slower network still finishes in the background, so the update
	// is in place by the next start: the wait can never starve it.
	done, found := make(chan bool, 1), make(chan struct{})
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), updateWait)
		defer cancel()
		o := updateOf(exe)
		o.Found = func() { close(found) }
		res, _ := update.Run(ctx, o)
		done <- res.Swapped
	}()
	newer := found
	for limit := time.After(autoAskWait); ; {
		select {
		case swapped := <-done:
			if swapped {
				restartInto(exe)
			}
			return
		case <-newer:
			newer, limit = nil, time.After(autoUpdateWait)
		case <-limit:
			return
		}
	}
}

// watchReleases checks for a newer release on every tick while axon runs and
// installs it, once per release: a running task is never touched.
func watchReleases(ctx context.Context, tick <-chan time.Time, say func(string), install func() string) {
	client := &http.Client{Timeout: 20 * time.Second}
	told := version
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
		if held() {
			continue
		}
		tag, err := update.Latest(ctx, client, releaseAPIURL())
		if err != nil || tag == "" || !update.Older(told, tag) {
			continue
		}
		told = tag
		// Installed now, without asking; the running task is not touched and
		// the next start runs the new release.
		say(install())
	}
}

// installUpdate is /update: it installs the latest release for the next start.
func installUpdate() string {
	exe, err := executable()
	if err != nil {
		return "update: locate executable: " + err.Error()
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateWait)
	defer cancel()
	res, err := update.Run(ctx, updateOf(exe))
	if err != nil {
		return err.Error()
	}
	if res.Swapped {
		return res.Text + ". Restart axon when you are ready to use it."
	}
	return res.Text
}

// held reports whether the user picked the version of this binary, so nothing
// replaces it unasked.
func held() bool {
	exe, err := executable()
	return err == nil && update.Held(exe) != ""
}

// restartInto runs the freshly swapped binary with the same arguments and
// exits with its code, so the user lands in the new version without asking.
func restartInto(exe string) {
	// On Unix axon becomes the new binary, so whoever started it still holds the
	// right process. Windows has no exec and falls through to a child process.
	env := append(os.Environ(), justUpdatedEnv+"=1")
	_ = syscall.Exec(exe, append([]string{exe}, os.Args[1:]...), env)
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	cmd.Env = env
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			os.Exit(ee.ExitCode())
		}
		return // could not start it: carry on in this version
	}
	os.Exit(0)
}

func updateCmd(args []string) error {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	checkOnly := fs.Bool("check", false, "check whether a newer release exists without installing")
	force := fs.Bool("force", false, "reinstall even if already on the latest version or previously failed")
	if err := fs.Parse(args); err != nil {
		return err
	}
	exe, err := executable()
	if err != nil {
		return fmt.Errorf("update: locate executable: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateWait)
	defer cancel()
	o := updateOf(exe)
	o.CheckOnly, o.Force = *checkOnly, *force
	res, err := update.Run(ctx, o)
	if err != nil {
		return err
	}
	fmt.Println(res.Text)
	return nil
}

// updateOf is an update of the program at exe, which is the one running.
func updateOf(exe string) update.Options {
	return update.Options{URL: releaseAPIURL(), Version: version, Exe: exe, State: defaultUpdateStatePath()}
}

func releaseAPIURL() string {
	if u := strings.TrimSpace(os.Getenv("AXON_RELEASE_API")); u != "" {
		return u
	}
	return update.Page
}

func defaultUpdateStatePath() string {
	dir := config.UserDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "update-state.json")
}
