package axon

import (
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"
)

// A run may have a wall-clock budget (AXON_TIME_BUDGET, in seconds). Models
// have no sense of time: without a clock they polish until they are killed
// and never report. With a budget, every tool result ends with the time used,
// and near the end the note tells the model to stop improving and report.
var (
	runStart   = time.Now()
	budgetOnce sync.Once
	budget     time.Duration
)

func timeBudget() time.Duration {
	budgetOnce.Do(func() {
		if n, err := strconv.Atoi(os.Getenv("AXON_TIME_BUDGET")); err == nil && n > 0 {
			budget = time.Duration(n) * time.Second
		}
	})
	return budget
}

// timeNote is appended to tool results; it is empty without a budget.
func timeNote() string {
	return timeNoteAt(time.Since(runStart), timeBudget())
}

func timeNoteAt(used, b time.Duration) string {
	if b <= 0 {
		return ""
	}
	u, t := int(used.Minutes()), int(b.Minutes())
	switch {
	case used >= b*9/10:
		return fmt.Sprintf("\n[runtime note: %dm of your %dm budget used. Write the report now, in your next reply: what is done and proven, and what is not.]", u, t)
	case used >= b*3/4:
		return fmt.Sprintf("\n[runtime note: %dm of your %dm budget used. Stop improving: finish the step in hand, run the final check, then report. Further polish goes in the report as not done.]", u, t)
	default:
		return fmt.Sprintf("\n[time: %dm of %dm used]", u, t)
	}
}
