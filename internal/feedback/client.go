package feedback

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/netx"
)

// Local is the Router as a plugin in the same process sees it: the methods of
// Client, but a claim ends with Told, as the way to the user can fail.
type Local struct {
	*Router
	// From is where a new listener starts, when that is not now: somebody
	// else told the news until then. Optional.
	From func() time.Time
}

func (l Local) Claim(_ context.Context, id int64) bool { return l.Router.claim(id) }

// Listen calls each for every piece of news from now on, until ctx ends.
func (l Local) Listen(ctx context.Context, each func(News)) {
	after := l.Latest()
	if l.From != nil {
		if at := l.From(); !at.IsZero() {
			after = min(after, at.UnixMilli())
		}
	}
	_ = l.Router.Listen(ctx, after, func(n News) error { each(n); return nil })
}

// Client is the Router as seen from another process.
type Client struct {
	BaseURL string // the daemon, such as http://127.0.0.1:19336
	Token   string // needed from outside this machine and its private network
}

// Say passes the user's words on. Any error's text can be told to the user.
func (c Client) Say(ctx context.Context, w Words) (Receipt, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var out Receipt
	if w.Key == "" {
		w.Key = control.NewKey()
	}
	res, err := c.do(ctx, http.MethodPost, "/v1/feedback", w)
	if control.Unanswered(err) && ctx.Err() == nil { // started anew while it listened
		res, err = c.do(ctx, http.MethodPost, "/v1/feedback", w)
	}
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	return out, json.NewDecoder(res.Body).Decode(&out)
}

// Trust is how often "done" was true.
func (c Client) Trust(ctx context.Context) (Trust, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var out Trust
	res, err := c.do(ctx, http.MethodGet, "/v1/feedback/trust", nil)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	return out, json.NewDecoder(res.Body).Decode(&out)
}

// Claim is Router.Claim. When the daemon cannot be asked, the answer is no.
func (c Client) Claim(ctx context.Context, id int64) bool {
	return c.post(ctx, "/v1/feedback/claim", map[string]any{"id": id})
}

// Hold is Router.Hold.
func (c Client) Hold(ctx context.Context, id int64) bool {
	return c.post(ctx, "/v1/feedback/hold", map[string]any{"id": id})
}

// Told ends a Hold: whether the user got it.
func (c Client) Told(id int64, reached bool) {
	c.post(context.Background(), "/v1/feedback/told", map[string]any{"id": id, "reached": reached})
}

func (c Client) post(ctx context.Context, path string, body any) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	res, err := c.do(ctx, http.MethodPost, path, body)
	if err == nil {
		res.Body.Close()
	}
	return err == nil
}

// Listen calls each for every piece of news from now on, until ctx ends. It
// reconnects by itself and catches up on what it missed meanwhile.
func (c Client) Listen(ctx context.Context, each func(News)) {
	after := int64(-1)
	for ctx.Err() == nil {
		c.stream(ctx, &after, each)
		select {
		case <-ctx.Done():
		case <-time.After(retryEvery):
		}
	}
}

func (c Client) stream(ctx context.Context, after *int64, each func(News)) {
	path := "/v1/feedback/news"
	if *after >= 0 {
		path += fmt.Sprintf("?after=%d", *after)
	}
	res, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return
	}
	defer res.Body.Close()
	lines := bufio.NewScanner(res.Body)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		if id, ok := strings.CutPrefix(lines.Text(), "id: "); ok {
			_, _ = fmt.Sscan(id, after)
		} else if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
			var n News
			if json.Unmarshal([]byte(data), &n) == nil {
				each(n)
			}
		}
	}
}

func (c Client) do(ctx context.Context, method, path string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	res, err := netx.NewClient(netx.Options{Transport: netx.Machines}).Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		return nil, errors.New(strings.TrimSpace(string(msg)))
	}
	return res, nil
}
