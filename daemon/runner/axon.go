package runner

import (
	"strconv"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/piece"
)

// NewAxonDriver drives Axon's own agents the way it drives everyone else's:
// each one is a program of its own that speaks ACP.
func NewAxonDriver(baseFolder string, may May) *ACPDriver {
	coder, args, err := piece.Program(piece.Coder)
	if err != nil {
		coder = "axon-coder" // starting it will say that it is not here
	}
	return &ACPDriver{
		RunnerKind:  "axon",
		RunnerLabel: "Axon",
		Bin:         coder,
		ExtraArgs:   args,
		BaseFolder:  baseFolder,
		May:         may,
		own:         true,
	}
}

// axonArgs starts an agent as spec asks, with its session kept under sessionID.
func axonArgs(spec home.SpawnSpec, sessionID string) (args, env []string) {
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
	if m := home.NormalizeModel(spec.Model); m != "" {
		env = append(env, "AXON_MODEL="+m)
	}
	return args, env
}
