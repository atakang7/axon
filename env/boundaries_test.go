package env

import (
	"go/build"
	"strings"
	"testing"
)

// The daemon and its client know neither the agent nor axon voice: what they
// need of either is handed in by the command that starts them.
func TestTheDaemonDoesNotKnowTheAgentOrVoice(t *testing.T) {
	for _, dir := range []string{".", "client", "mirror", "node", "roster", "control", "cycle", "feedback", "fleet"} {
		pkg, err := build.ImportDir(dir, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range pkg.Imports {
			for _, bad := range []string{"runtime", "voice", "coding"} {
				if p := "github.com/atakang7/axon/v2/" + bad; path == p || strings.HasPrefix(path, p+"/") {
					t.Errorf("env/%s imports %s", dir, path)
				}
			}
		}
	}
}
