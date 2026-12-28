package main

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/atakang7/axon/v2/internal/recall"

	"github.com/atakang7/axon/v2"
)

// contextCmd is `axon context [--focus id] [--git] [-v] message...`: what the
// context assembler would push before the model sees the message.
func contextCmd(args []string) error {
	fs := flag.NewFlagSet("context", flag.ContinueOnError)
	focus := fs.String("focus", "", "comma list of focus projects, newest first")
	git := fs.Bool("git", false, "add uncommitted files of resolved projects")
	verbose := fs.Bool("v", false, "print every candidate")
	if err := fs.Parse(args); err != nil {
		return err
	}
	settings, err := axon.Load()
	if err != nil {
		return err
	}
	w, err := buildWorld(settings.World, axon.DataDir(settings))
	if err != nil {
		return err
	}
	path := settings.Memory.Path
	if path == "" {
		path = recall.DefaultMemoryPath()
	}
	mem, _ := recall.OpenMemory(path, nil)
	var f []string
	for _, x := range splitList(*focus) {
		if !strings.HasPrefix(x, "project:") {
			x = "project:" + x
		}
		f = append(f, x)
	}
	a := &recall.Assembler{World: w, Mem: mem, Git: *git}
	x := a.Assemble(context.Background(), recall.Turn{Message: strings.Join(fs.Args(), " "), Focus: f})
	if *verbose {
		for _, r := range x.Refs {
			fmt.Printf("%q confident=%v\n", r.Mention, r.Confident())
			for _, c := range r.Candidates {
				fmt.Printf("   %-36s score %.2f share %.2f  %s %v\n", c.Entity, c.Score, c.Share, c.By, c.Copies)
			}
		}
	}
	if x.Block == "" {
		fmt.Println("(nothing to load)")
	} else {
		fmt.Println(x.Block)
	}
	fmt.Printf("task %v · %d tokens · %v\n", x.Task, len(x.Block)/4, x.Took)
	return nil
}
