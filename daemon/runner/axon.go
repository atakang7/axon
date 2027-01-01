package runner

import (
	"os"
	"strconv"

	"github.com/atakang7/axon/v2/daemon/control"
)

// NewAxonDriver drives Axon's own agents the way it drives everyone else's:
// each one is a program of its own that speaks ACP. The program is the one this
// daemon runs from.
func NewAxonDriver(baseFolder string, may May) *ACPDriver {
	self, err := os.Executable()
	if err != nil {
		self = "axon"
	}
	return &ACPDriver{
		RunnerKind:  "axon",
		RunnerLabel: "Axon",
		Bin:         self,
		BaseFolder:  baseFolder,
		May:         may,
		own:         true,
	}
}

// axonArgs starts an agent as spec asks, with its session kept under sessionID.
func axonArgs(spec control.SpawnSpec, sessionID string) (args, env []string) {
	args = []string{"-acp", "-session", sessionID}
	if spec.Mode != "" {
		args = append(args, "-mode", spec.Mode)
	}
	if spec.NoReasoning {
		args = append(args, "-no-reasoning")
	}
	if spec.ContextLimit > 0 {
		args = append(args, "-context-limit", strconv.Itoa(spec.ContextLimit))
	}
	env = append(env, "AXON_ENV_CHILD=") // the daemon's own mark, not its agents'
	if m := control.NormalizeModel(spec.Model); m != "" {
		env = append(env, "AXON_MODEL="+m)
	}
	return args, env
}
