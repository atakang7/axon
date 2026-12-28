package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/fleet"
	"github.com/atakang7/axon/v2/internal/runner"
)

// fleetTools puts the Fleet in the hands of an agent it holds.
func fleetTools(mgr *control.Manager, self control.SpawnSpec) []axon.Tool {
	self.Machine = mgr.Machine()
	def, fn := fleet.AgentTool(mgr, self)
	return []axon.Tool{{Name: def.Name, Description: def.Description, Schema: def.Parameters, Fn: fn}}
}

// projectPlace finds the folder of a project by name: in the shared folder,
// which every machine has, else in this machine's own. A helper is refused
// when it is in neither, so it does not work in the wrong folder.
func projectPlace(folder string, shared func(name string) (string, error)) func(control.SpawnSpec) (control.SpawnSpec, error) {
	return func(s control.SpawnSpec) (control.SpawnSpec, error) {
		if s.Cwd != "" || s.Project == "" || filepath.IsAbs(s.Project) {
			return s, nil
		}
		dir, err := shared(s.Project)
		if err == nil {
			s.Cwd = dir
			return s, nil
		}
		if len(s.StartedBy) > 0 && runner.WorkDir(folder, s) == runner.WorkDir(folder, control.SpawnSpec{}) &&
			!strings.EqualFold(filepath.Base(folder), s.Project) {
			return s, fmt.Errorf("no project %q on this machine: not in %s, and %w", s.Project, folder, err)
		}
		return s, nil
	}
}

func fleetCommand(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	local := &control.HTTPClient{BaseURL: "http://" + axon.LocalEnvAddr(), Token: axon.String("AXON_ENVD_TOKEN")}
	return fleet.Command(ctx, local, args, os.Stdout)
}
