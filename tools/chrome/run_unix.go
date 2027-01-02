//go:build !windows

package chrome

import (
	"os"
	"syscall"
)

// runNode becomes node: the same process, pipes and process group, so whoever
// ends this program ends the bridge.
func runNode(node string, args []string) error {
	return syscall.Exec(node, append([]string{node}, args...), os.Environ())
}
