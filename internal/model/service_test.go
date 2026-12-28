package model

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// The answers of real services, by the shape each sends them in.
var services = map[string]string{
	"OpenRouter": `: OPENROUTER PROCESSING

data: {"id":"gen-1","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}

data: {"id":"gen-1","choices":[{"index":0,"delta":{"role":"assistant","content":"","reasoning":"look first"},"finish_reason":null}]}

data: {"id":"gen-1","choices":[{"index":0,"delta":{"content":"Yes."},"finish_reason":null}]}

data: {"id":"gen-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"read","arguments":""}}]}}]}

data: {"id":"gen-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"path\":"}}]}}]}

data: {"id":"gen-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.go\"}"}}]},"finish_reason":"tool_calls"}]}

data: {"id":"gen-1","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":4,"cost":0.001,"prompt_tokens_details":{"cached_tokens":8}}}

data: [DONE]

`,
	"DeepSeek": `data: {"choices":[{"index":0,"delta":{"role":"assistant","content":null,"reasoning_content":"look first"},"finish_reason":null}]}

data: {"choices":[{"index":0,"delta":{"content":"Yes.","reasoning_content":null},"finish_reason":null}]}

data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"read","arguments":"{\"path\":\"a.go\"}"}}]},"finish_reason":null}]}

data: {"choices":[{"index":0,"delta":{"content":""},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":4,"prompt_cache_hit_tokens":8}}

data: [DONE]

`,
	// Python's own JSON writes a space after each colon.
	"a server written in Python": `data: {"choices": [{"index": 0, "delta": {"role": "assistant", "reasoning": "look first"}, "finish_reason": null}], "error": null}

data: {"choices": [{"index": 0, "delta": {"content": "Yes."}, "finish_reason": null}], "error": null}

data: {"choices": [{"index": 0, "delta": {"tool_calls": [{"index": 0, "id": "c1", "type": "function", "function": {"name": "read", "arguments": "{\"path\":\"a.go\"}"}}]}, "finish_reason": "tool_calls"}], "error": null}

data: {"choices": [], "usage": {"prompt_tokens": 10, "completion_tokens": 4, "cache_read_input_tokens": 8}}

`, // and it sends no [DONE]
}

func wantedAnswer() *Msg {
	call := ToolCall{ID: "c1", Type: "function"}
	call.Function.Name, call.Function.Arguments = "read", `{"path":"a.go"}`
	return &Msg{Role: "assistant", Content: "Yes.", Reasoning: "look first", ToolCalls: []ToolCall{call}}
}

// service answers every request with what reply writes.
func service(t *testing.T, reply http.HandlerFunc) (*Client, *atomic.Int64) {
	t.Helper()
	var asked atomic.Int64
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		reply(w, r)
	}))
	t.Cleanup(s.Close)
	c, err := NewClient(ClientConfig{Provider: Provider{BaseURL: s.URL, Model: "m"}})
	if err != nil {
		t.Fatal(err)
	}
	return c, &asked
}

func ask(c *Client) (*Msg, error) {
	return c.Complete(context.Background(), Request{Messages: []Msg{{Role: "user", Content: "hi"}}})
}

func bothWays(t *testing.T, f func(t *testing.T)) {
	for _, ms := range []string{"0", "5000"} {
		t.Run("second request after "+ms, func(t *testing.T) {
			t.Setenv("AXON_HEDGE_MS", ms)
			f(t)
		})
	}
}

func TestEveryServiceGivesTheSameAnswer(t *testing.T) {
	bothWays(t, func(t *testing.T) {
		for name, sent := range services {
			c, _ := service(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, sent) })
			var used [3]int
			got, err := c.Complete(context.Background(), Request{
				Messages: []Msg{{Role: "user", Content: "hi"}},
				Stream: Stream{
					Usage:  func(p, n int, _ float64) { used[0], used[1] = p, n },
					Cached: func(n int) { used[2] = n },
				},
			})
			if err != nil || !reflect.DeepEqual(got, wantedAnswer()) || used != [3]int{10, 4, 8} {
				t.Errorf("%s: %+v, %v, used %v", name, got, err, used)
			}
		}
	})
}

// A connection that ends early, politely or not, is never a finished answer:
// half a sentence would end the work and half an argument would run a tool.
func TestAnAnswerCutAnywhereIsNoAnswer(t *testing.T) {
	bothWays(t, func(t *testing.T) {
		for name, sent := range services {
			end := strings.LastIndex(sent, `"tool_calls"`) // where it says why it stopped
			if name == "DeepSeek" || name == "OpenRouter" {
				end = strings.LastIndex(sent, `"finish_reason":"tool_calls"`)
			}
			for _, politely := range []bool{true, false} {
				var at int
				c, _ := service(t, func(w http.ResponseWriter, _ *http.Request) {
					_, _ = io.WriteString(w, sent[:at])
					if !politely {
						w.(http.Flusher).Flush()
						panic(http.ErrAbortHandler)
					}
				})
				for at = 0; at < end; at += 23 {
					if got, err := ask(c); !errors.Is(err, io.ErrUnexpectedEOF) {
						t.Fatalf("%s cut at %d, politely %v: %+v, %v", name, at, politely, got, err)
					}
				}
			}
		}
	})
}

// A reply that ran out of room is still handed over: the caller sees that it is
// only thinking and gives it more.
func TestAnAnswerOutOfRoomIsHandedOver(t *testing.T) {
	bothWays(t, func(t *testing.T) {
		c, _ := service(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"reasoning":"hmm"}}]}`+"\n\n"+`data: {"choices":[{"delta":{},"finish_reason":"length"}]}`+"\n\n")
		})
		if got, err := ask(c); err != nil || got.Reasoning != "hmm" {
			t.Errorf("%+v, %v", got, err)
		}
	})
}

func TestARefusalSaysWhatTheServiceSaid(t *testing.T) {
	bothWays(t, func(t *testing.T) {
		t.Cleanup(func() { throttled.Store(0) })
		long := strings.Repeat("ş", errorBodyLimit)
		for _, how := range []string{"status", "in the stream", "after some words", "plain"} {
			for _, code := range []int{429, 500, 502} {
				throttled.Store(0)
				c, asked := service(t, func(w http.ResponseWriter, _ *http.Request) {
					body := fmt.Sprintf(`{"error":{"code":%d,"message":"x%s"}}`, code, long)
					switch how {
					case "status":
						w.WriteHeader(code)
						_, _ = io.WriteString(w, body)
					case "after some words":
						_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"content":"Ye"}}]}`+"\n\ndata: "+body+"\n\n")
					case "in the stream":
						_, _ = io.WriteString(w, "data: "+body+"\n\n")
					case "plain":
						_, _ = io.WriteString(w, body)
					}
				})
				got, err := ask(c)
				var api *APIError
				if !errors.As(err, &api) || api.Status != code {
					t.Errorf("%d %s: %+v, %v", code, how, got, err)
					continue
				}
				if !utf8.ValidString(api.Body) {
					t.Errorf("%d %s: a letter is cut in half", code, how)
				}
				if asked.Load() != 1 {
					t.Errorf("%d %s: asked %d times", code, how, asked.Load())
				}
			}
		}
	})
}

// Once words come, no second request is paid for, however the service writes them.
func TestASecondRequestOnlyWhenNothingComes(t *testing.T) {
	t.Setenv("AXON_HEDGE_MS", "150")
	for name, sent := range services {
		// Words alone, without the tool that every service announces alike.
		i, j := strings.Index(sent, "\n\ndata: {\"id\":\"gen-1\",\"choices\":[{\"index\":0,\"delta\":{\"tool"), strings.Index(sent, "\n\ndata: [DONE]")
		if i < 0 {
			i = strings.Index(sent, "Yes.")
			i += strings.Index(sent[i:], "\n\n")
		}
		if j < 0 {
			j = strings.LastIndex(sent, "\n\ndata:")
		}
		sent = sent[:i] + "\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}" + sent[j:]
		words := wantedAnswer()
		words.ToolCalls = nil
		c, asked := service(t, func(w http.ResponseWriter, _ *http.Request) {
			parts := strings.SplitAfter(sent, "\n\n")
			for _, p := range parts[:len(parts)-3] {
				_, _ = io.WriteString(w, p)
				w.(http.Flusher).Flush()
			}
			time.Sleep(400 * time.Millisecond)
			_, _ = io.WriteString(w, parts[len(parts)-3]+parts[len(parts)-2])
		})
		if got, err := ask(c); err != nil || !reflect.DeepEqual(got, words) || asked.Load() != 1 {
			t.Errorf("%s: asked %d times: %+v, %v", name, asked.Load(), got, err)
		}
	}

	// Life signs without words are not an answer: the second request gives it.
	var first sync.Once
	sent := services["OpenRouter"]
	c, asked := service(t, func(w http.ResponseWriter, r *http.Request) {
		stuck := false
		first.Do(func() { stuck = true })
		if stuck {
			_, _ = io.WriteString(w, `data: {"choices":[{"delta":{"role":"assistant","content":"","tool_calls":null}}],"error":null}`+"\n\n")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, sent)
	})
	if got, err := ask(c); err != nil || !reflect.DeepEqual(got, wantedAnswer()) || asked.Load() != 2 {
		t.Errorf("stuck: asked %d times: %+v, %v", asked.Load(), got, err)
	}
}

// One broken line must not take the healthy one with it.
func TestTheOtherRequestSavesABrokenOne(t *testing.T) {
	t.Setenv("AXON_HEDGE_MS", "50")
	var n atomic.Int64
	c, _ := service(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			_, _ = io.WriteString(w, ": wait\n\n")
			w.(http.Flusher).Flush()
			time.Sleep(200 * time.Millisecond)
			panic(http.ErrAbortHandler)
		}
		time.Sleep(400 * time.Millisecond)
		_, _ = io.WriteString(w, services["OpenRouter"])
	})
	if got, err := ask(c); err != nil || !reflect.DeepEqual(got, wantedAnswer()) {
		t.Errorf("%+v, %v", got, err)
	}
}

type closing struct {
	io.Reader
	closed func()
}

func (c closing) Close() error { c.closed(); return nil }

// Whoever stops asking leaves no line open.
func TestNoLineStaysOpenWhenTheAskerLeaves(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var opened, closed atomic.Int64
	a := make(chan attempt)
	go func() {
		a <- hedged(ctx, time.Millisecond, func(ctx context.Context) (io.ReadCloser, error) {
			if opened.Add(1) == 2 {
				cancel()
			}
			<-ctx.Done()
			time.Sleep(20 * time.Millisecond)
			return closing{strings.NewReader("data: [DONE]\n"), func() { closed.Add(1) }}, nil
		})
	}()
	if got := <-a; !errors.Is(got.err, context.Canceled) {
		t.Fatal(got.err)
	}
	for end := time.Now().Add(5 * time.Second); closed.Load() < 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%d of %d lines closed", closed.Load(), opened.Load())
		}
	}
}

// Whatever bytes come, reading them ends, and waiting for the first word first
// changes nothing about the answer.
func FuzzWhateverAServiceSends(f *testing.F) {
	for _, s := range services {
		f.Add([]byte(s))
		f.Add([]byte(s[:len(s)/2]))
	}
	f.Add([]byte(`{"error":{"code":500}}`))
	f.Add([]byte("data: {\"error\" : \"no\"}\n\ndata: [DONE]"))
	f.Add([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":-1}]}}]}`))
	f.Fuzz(func(t *testing.T, sent []byte) {
		open := func(context.Context) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(sent)), nil }
		ctx := context.Background()
		plain, err := readStream(ctx, bytes.NewReader(sent), Stream{}, func() {}, time.Minute)
		var waited *Msg
		a := hedged(ctx, time.Minute, open)
		werr := a.err
		if werr == nil {
			waited, werr = readStream(a.ctx, a.r, Stream{}, a.cancel, time.Minute)
		}
		a.cancel()
		if (err == nil) != (werr == nil) || !reflect.DeepEqual(plain, waited) {
			t.Fatalf("read at once: %+v, %v; after the first word: %+v, %v", plain, err, waited, werr)
		}
		if err == nil && plain == nil {
			t.Fatal("neither an answer nor an error")
		}
	})
}
