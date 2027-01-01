package acp

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// DoorDir returns the user-private folder holding live ACP Unix sockets on this
// machine (<TempDir>/axon-<uid>).
func DoorDir() (string, error) {
	dir := filepath.Join(os.TempDir(), "axon-"+strconv.Itoa(max(os.Getuid(), 0)))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() || os.Getuid() > 0 && fi.Mode().Perm()&0o077 != 0 {
		return "", &fs.PathError{Op: "open", Path: dir, Err: errors.New("other users may enter it")}
	}
	return dir, nil
}

// DoorPath returns the Unix socket path for process pid.
func DoorPath(pid int) (string, error) {
	dir, err := DoorDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, strconv.Itoa(pid)+".sock"), nil
}

// ListDoors returns the PIDs that currently have a socket file in DoorDir.
func ListDoors() []int {
	dir, err := DoorDir()
	if err != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var pids []int
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".sock") {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSuffix(name, ".sock"))
		if err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	return pids
}
