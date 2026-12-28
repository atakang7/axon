package proctree

import (
	"os"
	"os/exec"
	"sync"
	"testing"
)

// Many commands at the same moment all start, and all end.
func TestManyProgramsStartAtOnce(t *testing.T) {
	for range 5 {
		var all sync.WaitGroup
		for range 20 {
			all.Go(func() {
				cmd := exec.Command(os.Args[0], "-test.run=^$")
				g, err := Start(cmd)
				if err != nil {
					t.Errorf("not started: %v", err)
					return
				}
				if err := cmd.Wait(); err != nil {
					t.Errorf("did not end well: %v", err)
				}
				g.Close()
			})
		}
		all.Wait()
	}
}
