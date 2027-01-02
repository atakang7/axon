//go:build !windows

package e2e

import "os/exec"

// endIn ends every program that runs from a folder of this test.
func endIn(dir string) {
	for range 2 { // what the first round ended may have started another
		_ = exec.Command("/usr/bin/pkill", "-KILL", "-f", dir+"/axon").Run()
	}
}
