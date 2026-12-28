package axon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// A command on another machine can run for minutes. Like bash, env_exec
// waits a short while and then hands back a job id, so the agent keeps
// working; env_output collects the result or stops it.

// envExecWait is how long env_exec waits before a command becomes a job.
var envExecWait = 15 * time.Second

type envJob struct {
	env, command string
	started      time.Time
	cancel       context.CancelFunc
	done         chan struct{}
	out          string // set once done is closed
	err          error
}

type envJobs struct {
	mu   sync.Mutex
	next int
	jobs map[string]*envJob
}

// start runs the command detached from the tool call, so it outlives it.
// Stopping the job drops the request, and the daemon kills the command.
func (j *envJobs) start(e *Envs, env, command, dir string, timeout int) (string, *envJob) {
	ctx, cancel := context.WithCancel(context.Background())
	job := &envJob{env: env, command: command, started: time.Now(), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(job.done)
		defer cancel()
		out, code, err := e.Exec(ctx, env, command, dir, timeout)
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

// wait returns the job's result if it ends within d, otherwise a note that
// it is still running. A finished job is forgotten once its result is read.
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

func (e *Envs) execTool() Tool {
	return Tool{
		Name:        "env_exec",
		Description: "env_exec(env, command) → runs on that machine in this same project (shared: no copying needed) → output (or job id). With name it keeps running after you end, for servers and long work",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"env":     map[string]any{"type": "string", "description": "environment name from env_list"},
				"command": map[string]any{"type": "string"},
				"dir":     map[string]any{"type": "string", "description": "subfolder of the workspace (optional)"},
				"timeout": map[string]any{"type": "integer", "description": "seconds before the command is killed; default none, it runs until it ends"},
				"name":    map[string]any{"type": "string", "description": "optional: run it as a job of that machine under this name"},
			},
			"required": []string{"env", "command"},
		},
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct {
				Env, Command, Dir, Name string
				Timeout                 int
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return "", err
			}
			if a.Name != "" {
				if a.Timeout > 0 {
					return "", errors.New("a named job has no timeout; stop it with env_output")
				}
				return e.startNamed(ctx, a.Env, a.Name, a.Command, a.Dir)
			}
			id, _ := e.jobs.start(e, a.Env, a.Command, a.Dir, a.Timeout)
			out, err := e.jobs.wait(ctx, id, envExecWait)
			if ctx.Err() != nil {
				_, _ = e.jobs.stop(id) // the caller never learned its id
			}
			return out, err
		},
	}
}

func (e *Envs) outputTool() Tool {
	return Tool{
		Name:        "env_output",
		Description: "env_output(job, env?, send?, stop?) → output. env is needed for a named job; send types a line into it",
		Schema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"job":          map[string]any{"type": "string", "description": "id env_exec returned, e.g. env_1, or the name of a named job"},
				"env":          map[string]any{"type": "string", "description": "for a named job: the machine it runs on"},
				"send":         map[string]any{"type": "string", "description": "for a named job: a line to type into it"},
				"wait_seconds": map[string]any{"type": "integer", "description": "how long to wait, default 20, at most 300"},
				"stop":         map[string]any{"type": "boolean", "description": "stop the job instead"},
			},
			"required": []string{"job"},
		},
		Fn: func(ctx context.Context, args json.RawMessage) (string, error) {
			var a struct {
				Job         string
				Env, Send   string
				WaitSeconds int `json:"wait_seconds"`
				Stop        bool
			}
			if err := json.Unmarshal(args, &a); err != nil {
				return "", err
			}
			w := a.WaitSeconds
			if w <= 0 {
				w = 20
			}
			if w > 300 {
				w = 300
			}
			if a.Env != "" {
				return e.namedOutput(ctx, a.Env, a.Job, a.Send, a.Stop, time.Duration(w)*time.Second)
			}
			if a.Send != "" {
				return "", errors.New("only a named job can be sent text; give env too")
			}
			if a.Stop {
				return e.jobs.stop(a.Job)
			}
			return e.jobs.wait(ctx, a.Job, time.Duration(w)*time.Second)
		},
	}
}
