package main

import "os/exec"

// endIn ends every program that runs from a folder of this test.
func endIn(dir string) {
	cmd := exec.Command(`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "-NoProfile", "-Command",
		"Get-Process axon* | Where-Object { $_.Path -and (Split-Path $_.Path) -eq $env:AXON_END_IN } | Stop-Process -Force")
	cmd.Env = append(cmd.Environ(), "AXON_END_IN="+dir)
	for range 2 { // what the first round ended may have started another
		_ = cmd.Run()
		cmd = &exec.Cmd{Path: cmd.Path, Args: cmd.Args, Env: cmd.Env}
	}
}
