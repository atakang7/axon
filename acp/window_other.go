//go:build !windows

package acp

import "os/exec"

func noWindow(*exec.Cmd) {}
