package axon

import (
	"encoding/json"
	"regexp"
	"strconv"
)

// Long sleeps in shell commands are waiting, not work. The 2026-12-09
// history scan found about 3,100s of `sleep 150..300` in bash calls. A
// readiness poll with short sleeps ends as soon as the thing is ready.
var longSleep = regexp.MustCompile(`(?i)(?:\bsleep\s+|start-sleep\s+(?:-s(?:econds)?\s+)?|timeout\s+/t\s+)(\d+(?:\.\d+)?)`)

const maxSleepSeconds = 5

// sleepBlock refuses a shell command that sleeps longer than maxSleepSeconds.
func sleepBlock(name string, raw json.RawMessage) string {
	if name != toolExec && name != "exec" {
		return ""
	}
	var args map[string]any
	if json.Unmarshal(raw, &args) != nil {
		return ""
	}
	for _, m := range longSleep.FindAllStringSubmatch(argString(args, "command"), -1) {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil && n > maxSleepSeconds {
			return "refused: sleeping " + m[1] + "s is waiting, not work (limit " + strconv.Itoa(maxSleepSeconds) + "s). Poll for the condition instead and stop as soon as it holds, e.g. `for i in $(seq 50); do curl -sf URL && break; sleep 0.2; done`, or read a background job with bash_output."
		}
	}
	return ""
}
