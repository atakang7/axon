package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/daemon"
)

// envExecWait is how long env_exec waits before a command becomes a job.
var envExecWait = 15 * time.Second

// envTools are the agent's handles on the environments.
func envTools(e *daemon.Envs) []Tool {
	return []Tool{
		{
			Name:        "env_list",
			Description: "env_list() → other machines' daemons: name, OS, tools, command folder, shared mount",
			Schema:      map[string]any{"type": "object"},
			Fn: func(ctx context.Context, _ json.RawMessage) (string, error) {
				all := e.Discover(ctx)
				if len(all) == 0 {
					return "no environments found (run `axon env` on a machine)", nil
				}
				var b strings.Builder
				for _, st := range all {
					if !st.Known() {
						continue
					}
					fmt.Fprintf(&b, "%s  %s/%s  has: %s\n", st.Name, st.OS, st.Arch, strings.Join(st.Has, ","))
				}
				if b.Len() == 0 {
					return "machines answer on the network, but none showed that it is the user's: AXON_ENVD_TOKEN has to be the same on both", nil
				}
				return b.String(), nil
			},
		},
		envExecTool(e),
		envOutputTool(e),
		{
			Name:        "env_put",
			Description: "env_put(env, src, path) → copies a file to that machine, outside the shared workspace only (env_exec already sees the project files)",
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"env":  map[string]any{"type": "string"},
					"src":  map[string]any{"type": "string", "description": "file in this workspace"},
					"path": map[string]any{"type": "string", "description": "where to put it on that machine; relative = its command folder, ~ = its home"},
				},
				"required": []string{"env", "src", "path"},
			},
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				var a struct{ Env, Src, Path string }
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				full, n, err := e.Put(ctx, a.Env, a.Src, a.Path)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("copied %d bytes to %s:%s", n, a.Env, full), nil
			},
		},
		{
			Name:        "env_fetch",
			Description: "env_fetch(env, path, dest) → copies a file from outside that machine's shared workspace into this one (files env_exec writes in the project are already here)",
			Schema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"env":  map[string]any{"type": "string"},
					"path": map[string]any{"type": "string", "description": "path on that machine; ~ is its home"},
					"dest": map[string]any{"type": "string", "description": "where to put it in the workspace"},
				},
				"required": []string{"env", "path", "dest"},
			},
			Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
				var a struct{ Env, Path, Dest string }
				if err := json.Unmarshal(args, &a); err != nil {
					return "", err
				}
				n, err := e.Fetch(ctx, a.Env, a.Path, a.Dest)
				if err != nil {
					return "", err
				}
				return fmt.Sprintf("copied %d bytes from %s:%s to %s", n, a.Env, a.Path, a.Dest), nil
			},
		},
	}
}

func envExecTool(e *daemon.Envs) Tool {
	return Tool{
		Name:        "env_exec",
		Description: "env_exec(env, command) → runs on that machine in this same project (shared: no copying needed) → output (or job id)",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"env":     map[string]any{"type": "string", "description": "environment name from env_list"},
				"command": map[string]any{"type": "string"},
				"dir":     map[string]any{"type": "string", "description": "subfolder of the workspace (optional)"},
				"timeout": map[string]any{"type": "integer", "description": "seconds before the command is killed; default none, it runs until it ends"},
			},
			"required": []string{"env", "command"},
		},
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct {
				Env, Command, Dir string
				Timeout           int
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return "", err
			}
			id := e.Start(a.Env, a.Command, a.Dir, a.Timeout)
			out, err := e.Wait(ctx, id, envExecWait)
			if ctx.Err() != nil {
				_, _ = e.Stop(id) // the caller never learned its id
			}
			return out, err
		},
	}
}

func envOutputTool(e *daemon.Envs) Tool {
	return Tool{
		Name:        "env_output",
		Description: "env_output(job, stop?) → output",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"job":          map[string]any{"type": "string", "description": "id env_exec returned, e.g. env_1"},
				"wait_seconds": map[string]any{"type": "integer", "description": "how long to wait, default 20, at most 300"},
				"stop":         map[string]any{"type": "boolean", "description": "stop the job instead"},
			},
			"required": []string{"job"},
		},
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct {
				Job         string
				WaitSeconds int `json:"wait_seconds"`
				Stop        bool
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return "", err
			}
			if a.Stop {
				return e.Stop(a.Job)
			}
			w := a.WaitSeconds
			if w <= 0 {
				w = 20
			}
			if w > 300 {
				w = 300
			}
			return e.Wait(ctx, a.Job, time.Duration(w)*time.Second)
		},
	}
}
