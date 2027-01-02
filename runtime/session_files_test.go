package axon

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/atakang7/axon/v2/runtime/internal/atomicfile"
)

// testFiles keeps sessions as files, so a test can look at what was saved. The
// real plug lives in plug/files, which this package's own tests cannot import.
type testFiles struct{}

func (testFiles) Load(path string) ([]byte, error) { return os.ReadFile(path) }

func (testFiles) Save(path string, session []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(path, session, 0o600)
}

func (testFiles) SetAside(path, label string) (string, error) {
	kept := path + "." + label
	return kept, os.Rename(path, kept)
}

func (testFiles) List() ([]SessionMeta, error) { return nil, fs.ErrNotExist }

// sessionAt goes on with the session saved at path, or starts it there.
func sessionAt(path string) *Session {
	s, err := OpenSession(testFiles{}, path)
	if err != nil {
		panic(err)
	}
	return s
}

// sessionFromEnv is the session at AXON_SESSION_PATH, which baseConfig sets.
func sessionFromEnv() *Session { return sessionAt(os.Getenv("AXON_SESSION_PATH")) }
