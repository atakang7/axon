package fleet

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

const usage = `fleet: your agents, on all your machines

  fleet                       who is there
  fleet start JOB...          start an agent on a job, in this folder
        -name NAME            what to call it
        -on MACHINE           where (default: here)
        -with WORKER          axon, claude, codex or antigravity (default: axon)
        -project FOLDER       a project by its folder name
  fleet send NAME MESSAGE...  tell it something; it drops what it is doing
        -next                 let it finish first
  fleet show NAME             its last answer
  fleet stop NAME             stop it and everyone it started
  fleet watch                 what happens, as it happens
`

// Command is the fleet command. local is this machine's daemon.
func Command(ctx context.Context, local *control.HTTPClient, args []string, out io.Writer) error {
	f := Fleet{local}
	action, rest := "list", args
	if len(args) > 0 {
		action, rest = args[0], args[1:]
	}
	fs := flag.NewFlagSet("fleet "+action, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	name, on := fs.String("name", "", ""), fs.String("on", "", "")
	with, project, next := fs.String("with", "", ""), fs.String("project", "", ""), fs.Bool("next", false, "")
	if action == "-h" || action == "--help" || action == "help" {
		_, err := io.WriteString(out, usage)
		return err
	}
	if err := fs.Parse(rest); err != nil {
		return fmt.Errorf("%w\n\n%s", err, usage)
	}
	rest = fs.Args()
	need := func(n int) error {
		if len(rest) < n {
			return errors.New("something is missing\n\n" + usage)
		}
		return nil
	}
	err := func() error {
		switch action {
		case "list":
			all, err := f.Local.House(ctx)
			if err == nil {
				fmt.Fprintln(out, Table(all, ""))
			}
			return err
		case "start":
			if err := need(1); err != nil {
				return err
			}
			spec := control.SpawnSpec{Name: *name, Machine: *on, Runner: *with, Project: *project,
				InitialPrompt: strings.Join(rest, " "), Fresh: true}
			if spec.Project == "" {
				cwd, err := os.Getwd()
				if err != nil {
					return err
				}
				spec.Project = filepath.Base(cwd)
				if *on == "" {
					spec.Cwd = cwd
				}
			}
			a, err := f.Start(ctx, spec)
			if err == nil {
				fmt.Fprintf(out, "%s works on it (%s)\n", a.Name, a.ID)
			}
			return err
		case "send":
			if err := need(2); err != nil {
				return err
			}
			a, err := f.Send(ctx, rest[0], strings.Join(rest[1:], " "), !*next)
			if err == nil {
				fmt.Fprintf(out, "sent to %s\n", a.Name)
			}
			return err
		case "show":
			if err := need(1); err != nil {
				return err
			}
			a, err := f.Find(ctx, rest[0])
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "%s on %s: %s\n", a.Name, a.Machine, a.Status)
			for _, s := range []string{a.LastError, a.LastReply} {
				if s != "" {
					fmt.Fprintf(out, "\n%s\n", s)
				}
			}
			return nil
		case "stop":
			if err := need(1); err != nil {
				return err
			}
			a, err := f.Stop(ctx, rest[0])
			if err == nil {
				fmt.Fprintf(out, "stopped %s\n", a.Name)
			}
			return err
		case "watch":
			return watch(ctx, local, out)
		}
		return fmt.Errorf("unknown: fleet %s\n\n%s", action, usage)
	}()
	if err != nil && strings.Contains(err.Error(), "refused") && strings.Contains(err.Error(), "dial") {
		return errors.New(`nothing answers on this machine; "axon env install" starts it, now and at every login`)
	}
	return err
}

// watch prints what every machine says until ctx ends. A machine that comes
// later, or back, is joined.
func watch(ctx context.Context, local *control.HTTPClient, out io.Writer) error {
	if _, err := local.Overview(ctx); err != nil {
		return err
	}
	var mu sync.Mutex
	on := map[string]bool{}
	follow := func(name string, cp control.ControlPlane) {
		defer func() { mu.Lock(); delete(on, name); mu.Unlock() }()
		events, err := cp.Subscribe(ctx)
		if err != nil {
			return
		}
		for ev := range events {
			switch ev.Kind {
			case control.EventToolStarted, control.EventToolFinished:
				continue // too many to read
			}
			mu.Lock()
			fmt.Fprintf(out, "%s  %-10s %-14s %s\n", ev.At.Local().Format("15:04:05"), ev.AgentID, ev.Kind, ev.Summary)
			mu.Unlock()
		}
	}
	for {
		if o, err := local.Overview(ctx); err == nil {
			for _, p := range o.Peers {
				mu.Lock()
				skip := on[p.Name] || !p.Online
				on[p.Name] = on[p.Name] || p.Online
				mu.Unlock()
				if skip {
					continue
				}
				if cp, err := local.At(ctx, p.Name); err == nil {
					go follow(p.Name, cp)
				} else {
					mu.Lock()
					delete(on, p.Name)
					mu.Unlock()
				}
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(5 * time.Second):
		}
	}
}
