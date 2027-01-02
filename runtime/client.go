package axon

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/runtime/internal/netx"
)

// errorBodyLimit caps how much of a failed response is kept: enough for a
// provider's JSON error, short of an HTML error page from a proxy.
const errorBodyLimit = 4096

// ClientConfig configures the shipped Model implementation.
//
// Every zero value falls back to DefaultSettings, so a client constructed with
// only a Provider behaves exactly as the documented defaults say.
type ClientConfig struct {
	// Provider is the endpoint, model name and credentials. Required.
	Provider Provider

	// MaxTokens is the default cap when a Request does not set its own.
	MaxTokens int

	// ContextLimit is the request's input-token ceiling. Zero means the
	// default, DefaultContextLimit; to send requests of any size, set
	// Unlimited instead. See ModelConfig.Limit.
	ContextLimit int

	// Unlimited turns the input budget off for this client: no request is
	// refused for its estimated size. It is what model.context_limit: 0
	// resolves to.
	Unlimited bool

	// ReasoningEffort is forwarded as reasoning.effort.
	ReasoningEffort string

	// ExcludeReasoning asks the provider to omit reasoning tokens entirely.
	ExcludeReasoning bool

	// Temperature overrides sampling temperature when non-nil.
	Temperature *float64

	// RequestTimeout bounds one whole streamed response.
	RequestTimeout time.Duration

	// IdleTimeout bounds the gap between two chunks, so a provider that goes
	// silent mid-response fails fast rather than holding the turn for the
	// whole of RequestTimeout.
	IdleTimeout time.Duration

	// Transport overrides http.DefaultTransport when non-nil (mTLS, proxy,
	// offline fakes).
	Transport http.RoundTripper

	// HTTPClient overrides the constructed http.Client when non-nil.
	HTTPClient *http.Client

	// Headers are optional extra HTTP headers added to every outgoing request
	// (e.g. provider attribution headers supplied by a model plug).
	Headers http.Header

	// TransformBody optionally mutates the serialized Chat Completions body
	// map before marshaling, letting a model plug inject its own switches.
	TransformBody func(ctx context.Context, req Request, body map[string]any)

	// AcceptsImages optionally reports whether this model accepts image parts
	// when Provider.Vision is nil.
	AcceptsImages func() bool

	// RequireCompleteStream fails a reply whose stream closed without an
	// explicit completion marker or was truncated.
	RequireCompleteStream bool

	// Offline rejects non-loopback outbound HTTP requests.
	Offline bool
}

// APIError is a non-2xx response from the provider.
//
// It carries the status as a number so callers can branch on it. The retry
// loop has to tell a rate limit from a bad request, and deciding that by
// matching the text of a message makes retry behaviour depend on wording
// nobody thinks of as load-bearing.
type APIError struct {
	// Status is the HTTP status code.
	Status int

	// Body is the response body, truncated to errorBodyLimit. Providers put
	// the actual reason here — an unknown model, an expired key — and
	// discarding it costs hours.
	Body string

	// RetryAfter is the duration the server asked us to wait before retrying,
	// parsed from the Retry-After response header. Zero means the server did
	// not provide one, so the caller should fall back to its own backoff.
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	if e.Body == "" {
		return fmt.Sprintf("API error %d", e.Status)
	}

	return fmt.Sprintf("API error %d: %s", e.Status, e.Body)
}

// Client is an OpenAI-compatible streaming Model. Safe for concurrent use.
type Client struct {
	http    *http.Client
	baseURL string
	cfg     ClientConfig
}

// NewClient builds a Model for any OpenAI-compatible endpoint.
func NewClient(cfg ClientConfig) (*Client, error) {
	url := strings.TrimRight(cfg.Provider.BaseURL, "/")
	if url == "" {
		return nil, fmt.Errorf("provider %q has no base_url", cfg.Provider.Name)
	}

	if !strings.HasSuffix(url, "/v1") {
		url += "/v1"
	}

	defaults := DefaultSettings().Model

	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = defaults.MaxTokens
	}
	if cfg.ContextLimit <= 0 {
		cfg.ContextLimit = DefaultContextLimit
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaults.RequestTimeout.Std()
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = defaults.IdleTimeout.Std()
	}

	hc := cfg.HTTPClient
	if hc == nil {
		hc = netx.NewClient(netx.Options{
			Timeout:       cfg.RequestTimeout,
			Transport:     cfg.Transport,
			Offline:       cfg.Offline,
			AllowLoopback: true,
		})
	}

	return &Client{
		http:    hc,
		baseURL: url,
		cfg:     cfg,
	}, nil
}

// Model reports which model this client talks to.
func (c *Client) Model() string {
	return c.cfg.Provider.Model
}

// ProviderName reports whose API this client talks to.
func (c *Client) ProviderName() string { return c.cfg.Provider.Name }

// BaseURL returns the normalized API root (including /v1).
func (c *Client) BaseURL() string {
	return c.baseURL
}

// Config returns a copy of this client's configuration.
func (c *Client) Config() ClientConfig {
	return c.cfg
}

// HTTPClient returns the underlying HTTP client used for requests.
func (c *Client) HTTPClient() *http.Client {
	return c.http
}

// AcceptsImages reports whether this client's model takes image parts.
func (c *Client) AcceptsImages() bool {
	if v := c.cfg.Provider.Vision; v != nil {
		return *v
	}
	if c.cfg.AcceptsImages != nil {
		return c.cfg.AcceptsImages()
	}
	return false
}

func (c *Client) selfCard() string {
	return selfCard(c.cfg.Provider.Model, c.AcceptsImages())
}

// Complete sends one request and assembles the reply, invoking req.Stream as output arrives.
func (c *Client) Complete(ctx context.Context, req Request) (*Msg, error) {
	// Every reply's prompt_tokens calibrates the meter for this model.
	payload, sizeErr := requestPayloadBytes(req)
	if sizeErr == nil {
		report := req.Stream.Usage
		req.Stream.Usage = func(prompt, completion int, cost float64) {
			meter.observe(c.Model(), payload, prompt)
			if report != nil {
				report(prompt, completion, cost)
			}
		}
	}
	body, err := c.requestBody(ctx, req)
	if err != nil {
		return nil, err
	}

	open := func(ctx context.Context) (io.ReadCloser, error) { return c.open(ctx, body) }
	if d := hedgeDelay(); d > 0 {
		a := hedged(ctx, d, open)
		defer a.cancel()
		if a.err != nil {
			return nil, a.err
		}
		defer a.body.Close()
		return readStream(a.ctx, a.r, req.Stream, a.cancel, c.cfg.IdleTimeout, c.cfg.RequireCompleteStream)
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	rc, err := open(ctx)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return readStream(ctx, rc, req.Stream, cancel, c.cfg.IdleTimeout, c.cfg.RequireCompleteStream)
}

// open sends one request and returns its body once the status is OK.
func (c *Client) open(ctx context.Context, body []byte) (io.ReadCloser, error) {
	httpReq, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		c.baseURL+"/chat/completions",
		bytes.NewReader(body),
	)
	if err != nil {
		return nil, err
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("Cache-Control", "no-cache")

	if key := c.cfg.Provider.APIKey; key != "" {
		httpReq.Header.Set("Authorization", "Bearer "+key)
	}
	for k, vals := range c.cfg.Headers {
		for _, v := range vals {
			httpReq.Header.Set(k, v)
		}
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		detail, _ := io.ReadAll(io.LimitReader(resp.Body, errorBodyLimit))
		if resp.StatusCode == http.StatusTooManyRequests {
			throttled.Store(time.Now().Add(throttleQuiet).UnixNano())
		}
		return nil, &APIError{
			Status:     resp.StatusCode,
			Body:       strings.TrimSpace(string(detail)),
			RetryAfter: max(parseRetryAfter(resp.Header.Get("Retry-After")), parseRateReset(resp.Header.Get("X-RateLimit-Reset"))),
		}
	}

	return resp.Body, nil
}

// parseRateReset reads X-RateLimit-Reset, the moment (epoch seconds or
// milliseconds) an account-wide limit lifts: a retry before it only fails
// again and adds to the rate that tripped it.
func parseRateReset(v string) time.Duration {
	n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	at := time.Unix(n, 0)
	if n > 1e12 {
		at = time.UnixMilli(n)
	}
	return max(0, time.Until(at))
}

// parseRetryAfter converts a Retry-After header value to a duration. Most
// providers send seconds ("5"), some send an HTTP-date; either way a value
// we cannot parse yields zero so the caller falls back to its own backoff.
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}

	if secs, err := strconv.Atoi(v); err == nil {
		if secs > 0 {
			return time.Duration(secs) * time.Second
		}
		return 0
	}

	if t, err := http.ParseTime(v); err == nil {
		d := time.Until(t)
		if d > 0 {
			return d
		}
	}

	return 0
}
