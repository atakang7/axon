// Package tools is the tools an agent uses on your other devices, through the
// daemon that runs there. Any agent that speaks MCP can use them: see Serve.
package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/daemon/client"
)

// Tool is one of them.
type Tool struct {
	Name        string                                                          `json:"name"`
	Description string                                                          `json:"description"`
	Schema      map[string]any                                                  `json:"inputSchema"`
	Fn          func(ctx context.Context, args json.RawMessage) (string, error) `json:"-"`
}

// ExecWait is how long env_exec waits before a command becomes a background job.
var ExecWait = 15 * time.Second

// failCap is how many env_* calls may fail in a row before the next one is
// refused: an unreachable machine does not come back by being asked again.
const failCap = 3

// Tools builds the agent's handles on remote machines, guarded by a shared
// consecutive-failure circuit breaker. Returns nil when e is nil.
func Tools(e *client.Envs) []Tool {
	if e == nil {
		return nil
	}
	jobs := &envJobs{envs: e}
	var fails atomic.Int32
	raw := []Tool{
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
					fmt.Fprintf(&b, "%s  %s/%s  has: %s\n", st.Name, st.OS, st.Arch, strings.Join(st.Has, ","))
				}
				return b.String(), nil
			},
		},
		jobs.execTool(),
		jobs.outputTool(),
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
	for i := range raw {
		fn := raw[i].Fn
		raw[i].Fn = func(ctx context.Context, args json.RawMessage) (string, error) {
			if fails.Load() >= failCap {
				fails.Add(-1) // let one probe through next time
				return "", fmt.Errorf("not run: env calls failed %d times in a row. Stop retrying; work in the local workspace or tell the user the env is down.", failCap)
			}
			out, err := fn(ctx, args)
			if err != nil {
				fails.Add(1)
			} else {
				fails.Store(0)
			}
			return out, err
		}
	}
	return raw
}

type envJob struct {
	env, command string
	started      time.Time
	cancel       context.CancelFunc
	done         chan struct{}
	asking       atomic.Bool // a person there is being asked to let it in
	out          string      // set once done is closed
	err          error
}

type envJobs struct {
	envs *client.Envs

	mu   sync.Mutex
	next int
	jobs map[string]*envJob
}

func (j *envJobs) start(env, command, dir string, timeout int) (string, *envJob) {
	ctx, cancel := context.WithCancel(context.Background())
	job := &envJob{env: env, command: command, started: time.Now(), cancel: cancel, done: make(chan struct{})}
	ctx = client.WhileAsking(ctx, job.asking.Store)
	go func() {
		defer close(job.done)
		defer cancel()
		out, code, err := j.envs.Exec(ctx, env, command, dir, timeout)
		if err != nil {
			job.err = err
			return
		}
		job.out = fmt.Sprintf("[%s exit %d]\n%s", env, code, out)
	}()
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.jobs == nil {
		j.jobs = map[string]*envJob{}
	}
	j.next++
	id := fmt.Sprintf("env_%d", j.next)
	j.jobs[id] = job
	return id, job
}

func (j *envJobs) wait(ctx context.Context, id string, d time.Duration) (string, error) {
	j.mu.Lock()
	job := j.jobs[id]
	j.mu.Unlock()
	if job == nil {
		return "", fmt.Errorf("no env job %q (finished jobs are reported once)", id)
	}
	select {
	case <-job.done:
		j.forget(id)
		return job.out, job.err
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(d):
		if job.asking.Load() {
			return fmt.Sprintf("%s has not started: %s is asking a person there to let you in, and waits up to 2 minutes for the answer.\nKeep waiting with env_output {\"job\": %q, \"wait_seconds\": 120}. Stopping it takes the question back.",
				id, job.env, id), nil
		}
		return fmt.Sprintf("%s still running on %s after %s: %s\nWait with env_output {\"job\": %q}, or stop it with \"stop\": true.",
			id, job.env, time.Since(job.started).Round(time.Second), job.command, id), nil
	}
}

func (j *envJobs) stop(id string) (string, error) {
	j.mu.Lock()
	job := j.jobs[id]
	j.mu.Unlock()
	if job == nil {
		return "", fmt.Errorf("no env job %q", id)
	}
	job.cancel()
	<-job.done
	j.forget(id)
	return fmt.Sprintf("%s stopped on %s after %s", id, job.env, time.Since(job.started).Round(time.Second)), nil
}

func (j *envJobs) forget(id string) {
	j.mu.Lock()
	delete(j.jobs, id)
	j.mu.Unlock()
}

func (j *envJobs) execTool() Tool {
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
			id, _ := j.start(a.Env, a.Command, a.Dir, a.Timeout)
			out, err := j.wait(ctx, id, ExecWait)
			if ctx.Err() != nil {
				_, _ = j.stop(id) // the caller never learned its id
			}
			return out, err
		},
	}
}

func (j *envJobs) outputTool() Tool {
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
				return j.stop(a.Job)
			}
			w := a.WaitSeconds
			if w <= 0 {
				w = 20
			}
			if w > 300 {
				w = 300
			}
			return j.wait(ctx, a.Job, time.Duration(w)*time.Second)
		},
	}
}
