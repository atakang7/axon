package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/atakang7/axon/agents/coder/costmap"
)

// costmapCmd is `axon costmap [trace]`: the saved-data answer to "where did
// the cost and the time go". Reads only what the trace already holds — no new
// state, no config, no network.
func costmapCmd(args []string) error {
	fs := flag.NewFlagSet("costmap", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "emit the raw JSON the editor consumes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: axon costmap [-json] [trace.jsonl]")
	}

	path := ""
	if fs.NArg() == 1 {
		path = fs.Arg(0)
	} else {
		path = costmap.DefaultPath()
		if path == "" {
			return fmt.Errorf("no trace found under the cache dir; run axon once first, or name a trace")
		}
	}

	run, err := costmap.Parse(path)
	if err != nil {
		return err
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(run)
	}

	fmt.Print(run.String())
	return nil
}
