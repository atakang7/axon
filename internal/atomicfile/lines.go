package atomicfile

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
)

// Append adds one line to the end of the file at path. Its folder must
// exist. A line that a power cut left unfinished is
// ended first, so that it doesn't take the new one with it.
func Append(path string, line []byte, perm fs.FileMode) error {
	var f *os.File
	err := patiently(path, func() (err error) {
		f, err = os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, perm)
		return err
	})
	if err != nil {
		return err
	}
	var whole []byte
	last := []byte{'\n'}
	if end, serr := f.Seek(0, io.SeekEnd); serr == nil && end > 0 {
		_, err = f.ReadAt(last, end-1)
	}
	if err == nil {
		if last[0] != '\n' {
			whole = append(whole, '\n')
		}
		whole = append(append(whole, line...), '\n')
		if _, err = f.Write(whole); err == nil {
			err = f.Sync()
		}
	}
	return errors.Join(err, f.Close())
}

// Lines reads the lines that Append wrote, however long. No file is no lines.
func Lines(path string) ([][]byte, error) {
	data, err := Read(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	var lines [][]byte
	for line := range bytes.Lines(data) {
		if line = bytes.TrimSpace(line); len(line) > 0 {
			lines = append(lines, line)
		}
	}
	return lines, err
}
