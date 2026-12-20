package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Jarvis talks to one text model, served by many providers on OpenRouter.
// OpenRouter does not publish their speed for it, so Jarvis measures it:
// every call streams and records time to first token and tokens per second
// for the provider that served it, and calls go to the fastest three.
// It is also where the money is guarded: every paid call passes spend().

const (
	speedTokens  = 60  // a typical Jarvis line, to weigh TTFT against throughput
	maxPerMinute = 12  // paid calls
	maxPerDay    = 400 // paid calls
	maxOutTokens = 300 // per call
	maxPrice     = 4.0 // USD per million completion tokens
	benchEvery   = 6 * time.Hour
	maxSaid      = 1200 // characters of speech or agent report sent on
)

// jarvisDailyUSD caps a day's spend; JARVIS_DAILY_USD overrides.
func jarvisDailyUSD() float64 {
	if v, err := strconv.ParseFloat(os.Getenv("JARVIS_DAILY_USD"), 64); err == nil && v > 0 {
		return v
	}
	return 0.5
}

type provSpeed struct {
	TTFT float64   `json:"ttft"` // seconds, smoothed
	TPS  float64   `json:"tps"`  // tokens per second, smoothed
	Fail int       `json:"fail"` // failures in a row
	At   time.Time `json:"at"`
}

type speedBoard struct {
	mu      sync.Mutex
	Bench   time.Time             `json:"bench"`
	Prov    map[string]*provSpeed `json:"prov"`
	Day     string                `json:"day"`
	DayN    int                   `json:"day_calls"`
	DayUSD  float64               `json:"day_usd"`
	minute  []time.Time
	names   map[string]string // provider display name -> tag of the last pick
	path    string
	logLine func(string)
}

var board = loadBoard()

func loadBoard() *speedBoard {
	b := &speedBoard{Prov: map[string]*provSpeed{}, names: map[string]string{}, path: filepath.Join(jarvisDir(), "providers.json")}
	if data, err := os.ReadFile(b.path); err == nil {
		_ = json.Unmarshal(data, b)
	}
	if b.Prov == nil {
		b.Prov = map[string]*provSpeed{}
	}
	b.logLine = func(s string) { fmt.Println(s) }
	return b
}

func (b *speedBoard) saveLocked() {
	if data, err := json.MarshalIndent(b, "", " "); err == nil {
		_ = os.WriteFile(b.path, data, 0o600)
	}
}

// score is the expected seconds for a typical line; lower is faster.
func (p *provSpeed) score() float64 {
	if p.TPS <= 0 {
		return math.Inf(1)
	}
	return p.TTFT + speedTokens/p.TPS + float64(p.Fail)*5
}

// order is the fastest three measured providers, best first.
func (b *speedBoard) order() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var tags []string
	for t, p := range b.Prov {
		if !math.IsInf(p.score(), 1) {
			tags = append(tags, t)
		}
	}
	sort.Slice(tags, func(i, j int) bool { return b.Prov[tags[i]].score() < b.Prov[tags[j]].score() })
	return tags[:min(3, len(tags))]
}

func (b *speedBoard) record(tag string, ttft, tps float64, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.Prov[tag]
	if p == nil {
		p = &provSpeed{}
		b.Prov[tag] = p
	}
	if err != nil {
		p.Fail++
	} else {
		k := 0.4
		if p.TPS == 0 {
			k = 1
		}
		p.TTFT += (ttft - p.TTFT) * k
		p.TPS += (tps - p.TPS) * k
		p.Fail = 0
	}
	p.At = time.Now()
	b.saveLocked()
}

var errBudget = errors.New("jarvis spend limit reached")

// spend admits one paid call, or refuses it once a limit is hit: calls a
// minute, calls a day, or dollars a day. The provider measure only answers
// to the dollar cap.
func (b *speedBoard) spend(bench bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := time.Now()
	if d := now.Format("2006-01-02"); d != b.Day {
		b.Day, b.DayN, b.DayUSD = d, 0, 0
	}
	keep := b.minute[:0]
	for _, t := range b.minute {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	b.minute = keep
	switch {
	case b.DayUSD >= jarvisDailyUSD():
		return fmt.Errorf("%w: $%.2f today (JARVIS_DAILY_USD)", errBudget, b.DayUSD)
	case bench:
		return nil
	case len(b.minute) >= maxPerMinute:
		return fmt.Errorf("%w: %d calls this minute", errBudget, maxPerMinute)
	case b.DayN >= maxPerDay:
		return fmt.Errorf("%w: %d calls today", errBudget, maxPerDay)
	}
	b.minute = append(b.minute, now)
	b.DayN++
	return nil
}

func (b *speedBoard) cost(usd float64) {
	b.mu.Lock()
	b.DayUSD += usd
	b.saveLocked()
	b.mu.Unlock()
}

type streamStat struct {
	provider  string
	ttft, tps float64
	cost      float64
}

// chatStream makes one streamed chat call with the given provider routing
// and reports how fast it came.
func chatStream(ctx context.Context, key, prompt string, asJSON bool, provider map[string]any, maxTokens int) (string, streamStat, error) {
	var st streamStat
	if err := board.spend(provider["allow_fallbacks"] == false); err != nil {
		return "", st, err
	}
	req := map[string]any{"model": jarvisRouteModel, "stream": true, "max_tokens": maxTokens,
		"messages":  []any{map[string]string{"role": "user", "content": prompt}},
		"reasoning": map[string]any{"enabled": false}, "provider": provider, "usage": map[string]any{"include": true}}
	if asJSON {
		req["response_format"] = map[string]string{"type": "json_object"}
	}
	data, _ := json.Marshal(req)
	start := time.Now()
	resp, err := openRouter(ctx, key, "chat/completions", "application/json", data)
	if err != nil {
		return "", st, err
	}
	defer resp.Body.Close()
	var text strings.Builder
	var first time.Time
	tokens := 0
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line, ok := bytes.CutPrefix(sc.Bytes(), []byte("data: "))
		if !ok || bytes.Equal(line, []byte("[DONE]")) {
			continue
		}
		var ev struct {
			Provider string `json:"provider"`
			Choices  []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *struct {
				Completion int     `json:"completion_tokens"`
				Cost       float64 `json:"cost"`
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(line, &ev) != nil {
			continue
		}
		if ev.Error != nil {
			return "", st, errors.New(ev.Error.Message)
		}
		if ev.Provider != "" {
			st.provider = ev.Provider
		}
		if len(ev.Choices) > 0 && ev.Choices[0].Delta.Content != "" {
			if first.IsZero() {
				first = time.Now()
			}
			text.WriteString(ev.Choices[0].Delta.Content)
		}
		if ev.Usage != nil {
			tokens, st.cost = ev.Usage.Completion, ev.Usage.Cost
		}
	}
	board.cost(st.cost)
	if err := sc.Err(); err != nil {
		return "", st, err
	}
	if first.IsZero() {
		return "", st, errors.New("no answer from " + jarvisRouteModel)
	}
	st.ttft = first.Sub(start).Seconds()
	if gen := time.Since(first).Seconds(); tokens > 1 && gen > 0.01 {
		st.tps = float64(tokens-1) / gen
	} else {
		st.tps = 1000 // all of it came in one chunk
	}
	return text.String(), st, nil
}

// chat asks the model, routed to the fastest providers measured so far,
// and learns from how fast the answer came.
func chat(ctx context.Context, key, prompt string, asJSON bool) (string, error) {
	order := board.order()
	provider := map[string]any{"sort": "latency", "max_price": map[string]any{"completion": maxPrice}}
	if len(order) > 0 {
		provider["order"] = order
	}
	var text string
	err := retryOnce(ctx, func() error {
		out, st, err := chatStream(ctx, key, prompt, asJSON, provider, maxOutTokens)
		if errors.Is(err, errBudget) {
			return err
		}
		tag := ""
		for _, t := range order { // credit the measured provider that served it
			if strings.EqualFold(strings.SplitN(t, "/", 2)[0], providerSlug(st.provider)) {
				tag = t
				break
			}
		}
		if tag != "" {
			board.record(tag, st.ttft, st.tps, err)
		}
		if err == nil {
			board.logLine(fmt.Sprintf("chat via %s: first token %.0f ms, %.0f tok/s, $%.6f", st.provider, st.ttft*1000, st.tps, st.cost))
		}
		text = out
		return err
	})
	return text, err
}

func providerSlug(name string) string {
	return strings.ToLower(strings.NewReplacer(" ", "-", ".", "-").Replace(name))
}

// benchProviders measures every provider of the model once (a tiny call
// each, about $0.003 in all) when the last measure is older than benchEvery.
func benchProviders(ctx context.Context, key string) {
	board.mu.Lock()
	fresh := time.Since(board.Bench) < benchEvery && len(board.Prov) > 0
	board.mu.Unlock()
	if fresh {
		return
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://openrouter.ai/api/v1/models/"+jarvisRouteModel+"/endpoints", nil)
	resp, err := jarvisHTTP.Do(req)
	if err != nil {
		return
	}
	var out struct {
		Data struct {
			Endpoints []struct {
				Tag     string `json:"tag"`
				Status  int    `json:"status"`
				Pricing struct {
					Completion string `json:"completion"`
				} `json:"pricing"`
			} `json:"endpoints"`
		} `json:"data"`
	}
	err = json.NewDecoder(resp.Body).Decode(&out)
	resp.Body.Close()
	if err != nil {
		return
	}
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	var spent float64
	var mu sync.Mutex
	for _, e := range out.Data.Endpoints {
		price, _ := strconv.ParseFloat(e.Pricing.Completion, 64)
		if e.Status != 0 || price*1e6 > maxPrice || e.Tag == "" {
			continue
		}
		wg.Add(1)
		go func(tag string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			_, st, err := chatStream(cctx, key, `Reply as JSON {"say":"..."} with a short friendly greeting of about ten words.`, true,
				map[string]any{"order": []string{tag}, "allow_fallbacks": false}, 40)
			if errors.Is(err, errBudget) {
				return
			}
			board.record(tag, st.ttft, st.tps, err)
			mu.Lock()
			spent += st.cost
			mu.Unlock()
		}(e.Tag)
	}
	wg.Wait()
	board.mu.Lock()
	board.Bench = time.Now()
	board.saveLocked()
	board.mu.Unlock()
	o := board.order()
	board.logLine(fmt.Sprintf("providers measured for $%.4f; fastest: %s", spent, strings.Join(o, ", ")))
}

// clip keeps text sent on to the model short.
func clip(s string) string {
	if r := []rune(s); len(r) > maxSaid {
		return string(r[:maxSaid])
	}
	return s
}
