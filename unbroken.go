package axon

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
)

// A tool or a model is somebody else's code. When it breaks, that one call
// has failed; Axon and everything else it is doing go on.

// held gives back t whose own breakdown is an ordinary failure, wherever it
// is run from.
func held(t Tool) Tool {
	run := t.Fn
	t.Fn = func(ctx context.Context, args json.RawMessage) (out string, err error) {
		defer broke(t.Name, &err)
		return run(ctx, args)
	}
	return t
}

func (a *Agent) setTools(tools []Tool) {
	for i := range tools {
		tools[i] = held(tools[i])
	}
	a.tools = a.withDelegate(tools)
}

func answer(ctx context.Context, m Model, req Request) (msg *Msg, err error) {
	defer broke("the model's connection", &err)
	return m.Complete(ctx, req)
}

// broke turns a panic into an error naming the line it came from.
func broke(who string, err *error) {
	p := recover()
	if p == nil {
		return
	}
	at := "an unknown place"
	pcs := make([]uintptr, 32)
	frames := runtime.CallersFrames(pcs[:runtime.Callers(2, pcs)])
	for f, more := frames.Next(); more; f, more = frames.Next() {
		if !strings.HasPrefix(f.Function, "runtime.") {
			at = fmt.Sprintf("%s:%d", f.File, f.Line)
			break
		}
	}
	*err = fmt.Errorf("%s broke down: %v (at %s)", who, p, at)
}
