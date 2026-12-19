package axon

import (
	"fmt"
	"bufio"
	"context"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// A provider sometimes queues a request for 10-30s before the first token,
// while keep-alive comments hold the stream open. When no real token has
// arrived after hedgeDelay, a second identical request is sent; the first to
// produce a token streams the reply and the other is cancelled.

// hedgeDelay is AXON_HEDGE_MS (0 disables), default 7s.
// firstTokenLimit bounds the wait for a reply's first token across both
// hedged attempts; the median is seconds, so a minute is a stuck request.
const firstTokenLimit = 60 * time.Second

func hedgeDelay() time.Duration {
	if v, ok := os.LookupEnv("AXON_HEDGE_MS"); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
			return time.Duration(n) * time.Millisecond
		}
	}
	if time.Now().UnixNano() < throttled.Load() {
		return 0 // the account is being throttled: a second request only adds to it
	}
	return 7 * time.Second
}

// throttled holds when the last 429 stops counting: until then requests are
// not hedged, since a duplicate request doubles the rate that was refused.
var throttled atomic.Int64

const throttleQuiet = 2 * time.Minute

// tokenLine is an SSE data line that carries model output, not a keep-alive
// or an empty role chunk.
var tokenLine = regexp.MustCompile(`"tool_calls"|"(content|reasoning|reasoning_content)":"[^"]`)

type attempt struct {
	body   io.ReadCloser
	r      io.Reader
	ctx    context.Context
	cancel context.CancelFunc
	err    error
	idx    int
}

// firstToken opens one request and reads until its first token line; the
// returned reader replays everything read so far, then the rest.
func firstToken(ctx context.Context, open func(context.Context) (io.ReadCloser, error)) attempt {
	actx, cancel := context.WithCancel(ctx)
	rc, err := open(actx)
	if err != nil {
		return attempt{cancel: cancel, err: err}
	}
	br := bufio.NewReaderSize(rc, 64<<10)
	var seen strings.Builder
	for {
		line, err := br.ReadString('\n')
		seen.WriteString(line)
		if strings.HasPrefix(line, "data:") && (tokenLine.MatchString(line) || strings.Contains(line, "[DONE]") || strings.Contains(line, `"error"`)) {
			return attempt{body: rc, r: io.MultiReader(strings.NewReader(seen.String()), br), ctx: actx, cancel: cancel}
		}
		if err != nil {
			// Ended before a token: hand over what came, the reader reports it.
			return attempt{body: rc, r: strings.NewReader(seen.String()), ctx: actx, cancel: cancel}
		}
	}
}

// hedged runs open once, and once more if no token came within delay.
func hedged(ctx context.Context, delay time.Duration, open func(context.Context) (io.ReadCloser, error)) attempt {
	results := make(chan attempt, 2)
	var cancels []context.CancelFunc
	run := func() {
		actx, cancel := context.WithCancel(ctx)
		i := len(cancels)
		cancels = append(cancels, cancel)
		go func() { a := firstToken(actx, open); a.idx = i; results <- a }()
	}
	run()
	failed := 0
	var firstErr attempt
	timer := time.NewTimer(delay)
	defer timer.Stop()
	// Both attempts can hang on the same slow route for minutes; past this
	// bound neither is worth waiting for, and a fresh retry usually answers fast.
	giveUp := time.NewTimer(firstTokenLimit)
	defer giveUp.Stop()
	for {
		select {
		case <-giveUp.C:
			for _, c := range cancels {
				c()
			}
			return attempt{cancel: func() {}, err: fmt.Errorf("%w: no first token in %s", ErrStreamStalled, firstTokenLimit)}
		case <-timer.C:
			if len(cancels) == 1 {
				run()
			}
		case a := <-results:
			if a.err != nil {
				a.cancel()
				failed++
				if firstErr.err == nil {
					firstErr = a
				}
				// One request: its error is the answer and retry logic owns it.
				if failed == len(cancels) {
					return firstErr
				}
				continue
			}
			// The winner keeps its own context; the others stop now.
			for i, c := range cancels {
				if i != a.idx {
					c()
				}
			}
			win := cancels[a.idx]
			inner := a.cancel
			a.cancel = func() { inner(); win() }
			if pending := len(cancels) - failed - 1; pending > 0 {
				go func() {
					for i := 0; i < pending; i++ {
						if l := <-results; l.body != nil {
							l.body.Close()
						}
					}
				}()
			}
			return a
		case <-ctx.Done():
			for _, c := range cancels {
				c()
			}
			return attempt{cancel: func() {}, err: ctx.Err()}
		}
	}
}
