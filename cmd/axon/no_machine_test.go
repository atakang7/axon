package main

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

// A test that got no machine is run again; a test that failed is not.
func TestOnlyATestWithoutAMachineRunsAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("releases are made on Linux")
	}
	for _, tool := range []string{"bash", "jq"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("needs " + tool)
		}
	}
	const (
		passed    = `{"conclusion":"success","runner_name":"a","steps":[{}]}`
		skipped   = `{"conclusion":"skipped","runner_name":"","steps":[]}`
		noMachine = `{"conclusion":"cancelled","runner_name":"","steps":[]}`
		failed    = `{"conclusion":"failure","runner_name":"a","steps":[{}]}`
		stopped   = `{"conclusion":"cancelled","runner_name":"a","steps":[{}]}`
	)
	for _, c := range []struct {
		jobs []string
		want string
	}{
		{[]string{passed, skipped, noMachine}, "again=true"},
		{[]string{passed, noMachine, failed}, "again=false"},
		{[]string{passed, stopped}, "again=false"}, // it ran too long
		{[]string{passed, skipped}, "again=false"},
		{nil, "again=false"},
	} {
		cmd := exec.Command("bash", "../../scripts/no_machine.sh")
		cmd.Stdin = strings.NewReader(`{"jobs":[` + strings.Join(c.jobs, ",") + `]}`)
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != c.want {
			t.Errorf("%v: %s, %v; want %s", c.jobs, got, err, c.want)
		}
	}
}
