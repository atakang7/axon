//go:build !windows

package sandbox

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"syscall"
)

// On Linux the room has a network of its own, with nobody else on it. A file,
// the proxy's socket, is carried in, and this program runs inside the room to
// put that socket where programs look for a proxy.

const (
	bridgeArg  = "-room-exec"
	bridgePath = "/tmp/.axon-room"
	bridgeAddr = "127.0.0.1:3128" // the room's own localhost
)

// Any program that opens rooms is also the bridge in them.
func init() {
	if len(os.Args) > 3 && os.Args[0] == bridgePath && os.Args[1] == bridgeArg {
		os.Exit(bridge(os.Args[2], os.Args[3], os.Args[4:]))
	}
}

// bridge runs program with the proxy behind socket within its reach.
func bridge(socket, program string, args []string) int {
	ln, err := net.Listen("tcp", bridgeAddr)
	if err != nil {
		fmt.Fprintln(os.Stderr, "sandbox:", err)
		return 126
	}
	go func() {
		for {
			near, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer near.Close()
				far, err := net.Dial("unix", socket)
				if err != nil {
					return
				}
				defer far.Close()
				join(far, near, near)
			}()
		}
	}()
	cmd := exec.Command(program, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	var ended *exec.ExitError
	switch {
	case err == nil:
		return 0
	case !errors.As(err, &ended):
		fmt.Fprintln(os.Stderr, "sandbox:", err)
		return 127
	}
	if st, ok := ended.Sys().(syscall.WaitStatus); ok && st.Signaled() {
		return 128 + int(st.Signal())
	}
	return ended.ExitCode()
}
