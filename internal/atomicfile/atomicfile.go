// Package atomicfile replaces files so that a reader sees the old content or
// the new, never half of it.
package atomicfile

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"time"
)

// Write replaces the file at path with data. Its folder must exist.
func Write(path string, data []byte, perm os.FileMode) error {
	tmp, err := writeTemp(path, data, perm)
	if err != nil {
		return err
	}
	if err = Replace(tmp, path); err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

// Read reads a file that others replace. On Windows that fails for a moment
// while it is being replaced, which must not pass for "there is nothing".
func Read(path string) ([]byte, error) {
	var data []byte
	err := patiently(path, func() (err error) {
		data, err = os.ReadFile(path)
		return err
	})
	return data, err
}

// patiently tries for two seconds to open the file at path, which another
// program may hold for a moment.
func patiently(path string, open func() error) error {
	err := open()
	for end := time.Now().Add(2 * time.Second); err != nil && !errors.Is(err, fs.ErrNotExist) && time.Now().Before(end); {
		if st, serr := os.Stat(path); serr == nil && st.IsDir() {
			return err
		}
		time.Sleep(time.Duration(2+rand.IntN(10)) * time.Millisecond)
		err = open()
	}
	return err
}

// Load reads what Save keeps. No file is an empty T. One that is damaged, or
// can't be read, is set aside and not deleted, so that Axon goes on and the
// next save doesn't destroy what may still be in it. An error means that it is
// still there.
func Load[T any](path string) (*T, error) {
	data, err := Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return new(T), nil
	}
	if err == nil {
		kept := new(T)
		if err = json.Unmarshal(data, kept); err == nil {
			return kept, nil
		}
	}
	aside := path + ".damaged"
	if merr := Replace(path, aside); merr != nil {
		return new(T), errors.Join(err, merr)
	}
	fmt.Fprintf(os.Stderr, "axon: %s could not be read (%v), so this starts fresh; the old file is %s\n", path, err, aside)
	return new(T), nil
}

// writeTemp writes data to a new file next to path and returns its name.
func writeTemp(path string, data []byte, perm os.FileMode) (string, error) {
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return "", err
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync() // or a power cut could leave the new name on an empty file
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp, perm)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return tmp, nil
}

// Replace moves tmp onto path. On Windows a rename onto a file that another
// process has open for a moment (a reader, a sync, a virus scan) fails with
// "Access is denied"; that hold lasts milliseconds, so trying again for up to
// two seconds turns a lost save into a late one.
func Replace(tmp, path string) error {
	err := os.Rename(tmp, path)
	// Many short tries: a file that is read all the time is free only briefly.
	for end := time.Now().Add(2 * time.Second); err != nil && time.Now().Before(end); {
		if _, serr := os.Stat(tmp); serr != nil {
			return err
		}
		time.Sleep(time.Duration(2+rand.IntN(10)) * time.Millisecond)
		err = os.Rename(tmp, path)
	}
	return err
}

// Save is Write for a file of Axon's own: only its user may read it, and its
// folder is made first.
func Save(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return Write(path, data, 0o600)
}
