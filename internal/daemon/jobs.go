package daemon

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// A command on another machine can run for minutes. Like bash, env_exec
// waits a short while and then hands back a job id, so the agent keeps
// working; env_output collects the result or stops it.

type job struct {
	env, command string
	started      time.Time
	cancel       context.CancelFunc
	done         chan struct{}
	out          string // set once done is closed
	err          error
}

type jobs struct {
	mu   sync.Mutex
	next int
	jobs map[string]*job
}

// start runs the command detached from the tool call, so it outlives it.
// Stopping the job drops the request, and the daemon kills the command.
func (j *jobs) start(e *Envs, env, command, dir string, timeout int) (string, *job) {
	ctx, cancel := context.WithCancel(context.Background())
	run := &job{env: env, command: command, started: time.Now(), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(run.done)
		defer cancel()
		out, code, err := e.Exec(ctx, env, command, dir, timeout)
		if err != nil {
			run.err = err
			return
		}
		run.out = fmt.Sprintf("[%s exit %d]\n%s", env, code, out)
	}()
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.jobs == nil {
		j.jobs = make(map[string]*job)
	}
	j.next++
	id := fmt.Sprintf("env_%d", j.next)
	j.jobs[id] = run
	return id, run
}

// wait returns the job's result if it ends within d, otherwise a note that
// it is still running. A finished job is forgotten once its result is read.
func (j *jobs) wait(ctx context.Context, id string, d time.Duration) (string, error) {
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

func (j *jobs) stop(id string) (string, error) {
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

// stopAll ends every command still running: the work they were for is over.
func (j *jobs) stopAll() {
	j.mu.Lock()
	jobs := j.jobs
	j.jobs = nil
	j.mu.Unlock()
	for _, job := range jobs {
		job.cancel()
		<-job.done
	}
}

func (j *jobs) forget(id string) {
	j.mu.Lock()
	delete(j.jobs, id)
	j.mu.Unlock()
}

// Start runs a command on a machine and gives the job's id at once.
func (e *Envs) Start(env, command, dir string, timeout int) string {
	id, _ := e.jobs.start(e, env, command, dir, timeout)
	return id
}

// Wait gives a job's output, or says after a while that it still runs.
func (e *Envs) Wait(ctx context.Context, id string, d time.Duration) (string, error) {
	return e.jobs.wait(ctx, id, d)
}

// Stop ends a job.
func (e *Envs) Stop(id string) (string, error) { return e.jobs.stop(id) }

// StopAll ends every job and waits until each has ended.
func (e *Envs) StopAll() { e.jobs.stopAll() }
