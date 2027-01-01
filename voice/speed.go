package voice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/internal/datadir"
	"github.com/atakang7/axon/v2/voice/brain"
)

// Axon Voice talks to one text model, served by many providers on OpenRouter.
// OpenRouter does not publish their speed for it, so Axon Voice measures it:
// every call streams and records time to first token and tokens per second
// for the provider that served it, and calls go to the fastest three.
// It is also where the money is guarded: every paid call passes spend().

const (
	speedTokens  = 60   // a typical Axon Voice line, to weigh TTFT against throughput
	maxOutTokens = 2048 // per call: large enough that long multi-minute instructions never truncate JSON
	benchEvery   = 6 * time.Hour
	maxSaid      = 16000 // characters of speech or agent report (~15 min of continuous speech)
)

// How many paid calls a minute and a day may hold.
var maxPerMinute, maxPerDay = 12, 400

// DisableCallLimits lifts per-minute and per-day voice API caps for tests.
func DisableCallLimits() { maxPerMinute, maxPerDay = 1<<30, 1<<30 }

// ResetBoard reloads the provider speed/budget board from the current voiceDir.
func ResetBoard() { board = loadBoard() }

// voiceDailyUSD caps a day's spend; AXON_VOICE_DAILY_USD overrides.
func voiceDailyUSD() float64 {
	if v, err := strconv.ParseFloat(os.Getenv("AXON_VOICE_DAILY_USD"), 64); err == nil && v > 0 {
		return v
	}
	return 0.5
}

type provSpeed struct {
	TTFT float64   `json:"ttft"` // seconds, smoothed
	TPS  float64   `json:"tps"`  // tokens per second, smoothed
	In   float64   `json:"in"`   // USD per prompt token
	Out  float64   `json:"out"`  // USD per completion token
	Fail int       `json:"fail"` // failures in a row
	At   time.Time `json:"at"`
}

type speedBoard struct {
	mu      sync.Mutex
	Model   string                `json:"model"` // whose providers these are; "" is the built-in agent's
	Bench   time.Time             `json:"bench"`
	Prov    map[string]*provSpeed `json:"prov"`
	Day     string                `json:"day"`
	DayN    int                   `json:"day_calls"`
	DayUSD  float64               `json:"day_usd"`
	Prompt  float64               `json:"prompt_tokens"` // a typical call's prompt, learned from real calls
	minute  []time.Time
	names   map[string]string // provider display name -> tag of the last pick
	path    string
	logLine func(string)
}

var board = loadBoard()

func loadBoard() *speedBoard {
	b := &speedBoard{Prov: map[string]*provSpeed{}, names: map[string]string{}, path: filepath.Join(datadir.Voice(), "providers.json")}
	if data, err := os.ReadFile(b.path); err == nil {
		_ = json.Unmarshal(data, b)
	}
	if b.Prov == nil {
		b.Prov = map[string]*provSpeed{}
	}
	b.logLine = func(s string) { log.Printf("axon voice: %s", s) }
	return b
}

// measure forgets the providers of another model when a new one is picked.
func (b *speedBoard) measure(model string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	had := b.Model
	if had == "" {
		had = brain.DefaultAgent().Model.Model
	}
	if had != model {
		b.Prov, b.Bench = map[string]*provSpeed{}, time.Time{}
	}
	b.Model = model
}

func (b *speedBoard) saveLocked() {
	if data, err := json.MarshalIndent(b, "", " "); err == nil {
		_ = os.WriteFile(b.path, data, 0o600)
	}
}

// seconds is the expected time for a typical line.
func (p *provSpeed) seconds() float64 {
	if p.TPS <= 0 {
		return math.Inf(1)
	}
	return p.TTFT + speedTokens/p.TPS + float64(p.Fail)*5
}

// score weighs speed against price equally: twice as fast is worth twice
// the price, no more. Lower is better.
func (b *speedBoard) score(p *provSpeed) float64 {
	prompt := b.Prompt
	if prompt == 0 {
		prompt = 1000
	}
	usd := prompt*p.In + speedTokens*p.Out
	if usd <= 0 {
		return math.Inf(1) // price unknown until measured
	}
	return p.seconds() * usd
}

// voiceBaseProvider goes first on every call; AXON_VOICE_PROVIDER overrides.
func voiceBaseProvider() string {
	if v := os.Getenv("AXON_VOICE_PROVIDER"); v != "" {
		return v
	}
	return "cloudflare"
}

// order is the base provider, then the two best measured ones for speed
// per dollar as fallbacks.
func (b *speedBoard) order() []string {
	base := voiceBaseProvider()
	out := []string{base}
	for _, t := range b.ranked() {
		if t != base && len(out) < 3 {
			out = append(out, t)
		}
	}
	return out
}

// ranked is every measured provider, best speed per dollar first.
func (b *speedBoard) ranked() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	var tags []string
	for t, p := range b.Prov {
		if !math.IsInf(b.score(p), 1) {
			tags = append(tags, t)
		}
	}
	sort.Slice(tags, func(i, j int) bool { return b.score(b.Prov[tags[i]]) < b.score(b.Prov[tags[j]]) })
	return tags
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

func (b *speedBoard) price(tag string, in, out float64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.Prov[tag]
	if p == nil {
		p = &provSpeed{}
		b.Prov[tag] = p
	}
	p.In, p.Out = in, out
}

var errBudget = errors.New("axon voice spend limit reached")

// admit is spend for a call somebody waits for: a full minute delays it
// instead of losing what the user said. It gives up at once when ctx would end
// before there is room.
func (b *speedBoard) admit(ctx context.Context, bench bool) error {
	for {
		err := b.spend(bench)
		var full minuteFull
		if !errors.As(err, &full) {
			return err
		}
		if end, ok := ctx.Deadline(); ok && time.Until(end) < full.wait {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(full.wait):
		}
	}
}

// minuteFull says there is room for another call after wait.
type minuteFull struct{ wait time.Duration }

func (minuteFull) Error() string {
	return fmt.Sprintf("%v: %d calls this minute", errBudget, maxPerMinute)
}
func (minuteFull) Unwrap() error { return errBudget }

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
	case b.DayUSD >= voiceDailyUSD():
		return fmt.Errorf("%w: $%.2f today (AXON_VOICE_DAILY_USD)", errBudget, b.DayUSD)
	case bench:
		return nil
	case len(b.minute) >= maxPerMinute:
		return minuteFull{time.Minute - now.Sub(b.minute[0]) + time.Millisecond}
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
	prompt    int
}

// chatStream makes one streamed chat call with the given provider routing
// and reports how fast it came.
func chatStream(ctx context.Context, key, prompt string, asJSON bool, provider map[string]any, maxTokens int) (string, streamStat, error) {
	return chatStreamMsgs(ctx, key, []map[string]string{{"role": "user", "content": prompt}}, asJSON, provider, maxTokens, 0)
}

func chatStreamMsgs(ctx context.Context, key string, messages []map[string]string, asJSON bool, provider map[string]any, maxTokens int, temp float64) (string, streamStat, error) {
	var st streamStat
	if err := board.admit(ctx, provider["allow_fallbacks"] == false); err != nil {
		return "", st, err
	}
	req := map[string]any{"model": mindModel(), "stream": true, "max_tokens": maxTokens,
		"messages":  messages,
		"reasoning": map[string]any{"enabled": false}, "provider": provider, "usage": map[string]any{"include": true}}
	if temp > 0 {
		req["temperature"] = temp
		req["presence_penalty"] = 0.4
		req["frequency_penalty"] = 0.3
	}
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
				Prompt     int     `json:"prompt_tokens"`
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
			tokens, st.cost, st.prompt = ev.Usage.Completion, ev.Usage.Cost, ev.Usage.Prompt
		}
	}
	board.cost(st.cost)
	if err := sc.Err(); err != nil {
		return "", st, err
	}
	if first.IsZero() {
		return "", st, errors.New("no answer from " + mindModel())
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
	return chatMsgs(ctx, key, []map[string]string{{"role": "user", "content": prompt}}, asJSON, 0)
}

func chatMsgs(ctx context.Context, key string, messages []map[string]string, asJSON bool, temp float64) (string, error) {
	order := board.order()
	provider := map[string]any{"sort": "latency"}
	if len(order) > 0 {
		provider["order"] = order
	}
	var text string
	err := retryOnce(ctx, func() error {
		out, st, err := chatStreamMsgs(ctx, key, messages, asJSON, provider, maxOutTokens, temp)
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
		if err == nil && st.prompt > 0 {
			board.mu.Lock()
			board.Prompt += (float64(st.prompt) - board.Prompt) * 0.3
			board.mu.Unlock()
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
	model := mindModel()
	board.measure(model)
	board.mu.Lock()
	fresh := time.Since(board.Bench) < benchEvery && len(board.Prov) > 0
	board.mu.Unlock()
	if fresh {
		return
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", openRouterURL()+"/models/"+model+"/endpoints", nil)
	resp, err := voiceHTTP.Do(req)
	if err != nil {
		return
	}
	var out struct {
		Data struct {
			Endpoints []struct {
				Tag     string `json:"tag"`
				Status  int    `json:"status"`
				Pricing struct {
					Prompt     string `json:"prompt"`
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
		if e.Status != 0 || e.Tag == "" {
			continue
		}
		in, _ := strconv.ParseFloat(e.Pricing.Prompt, 64)
		out, _ := strconv.ParseFloat(e.Pricing.Completion, 64)
		board.price(e.Tag, in, out)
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
