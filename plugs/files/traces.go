package files

import (
	"time"

	"github.com/atakang7/axon/plugs/tracefile"
	axon "github.com/atakang7/axon/runtime"
)

func init() {
	axon.RegisterTraces("file", func(o axon.TraceOpen) (axon.TraceStore, error) {
		if keep := o.Settings.Traces.Keep; keep > 0 {
			tracefile.Clean(time.Now().Add(-keep), tracefile.Spans)
		}
		f, err := tracefile.Create(o.Tell)
		if err != nil {
			return nil, err
		}
		return f, nil
	})
}
