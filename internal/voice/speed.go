package voice

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

const speedTokens = 60 // typical spoken line length for weighing TTFT vs TPS

// ProvSpeed records observed latency, throughput, and pricing for one
// OpenRouter serving provider.
type ProvSpeed struct {
	TTFT float64   `json:"ttft"` // seconds, smoothed
	TPS  float64   `json:"tps"`  // tokens/sec, smoothed
	In   float64   `json:"in"`   // USD per prompt token
	Out  float64   `json:"out"`  // USD per completion token
	Fail int       `json:"fail"` // consecutive failures
	At   time.Time `json:"at"`
}

// SpeedBoard is an instance-scoped OpenRouter provider speed ranker and
// daily/per-minute voice budget guard (zero package globals).
type SpeedBoard struct {
	mu           sync.Mutex
	DailyUSD     float64 `json:"-"`
	MaxPerMinute int     `json:"-"`
	MaxPerDay    int     `json:"-"`

	Bench  time.Time             `json:"bench"`
	Prov   map[string]*ProvSpeed `json:"prov"`
	Day    string                `json:"day"`
	DayN   int                   `json:"day_calls"`
	DayUSD float64               `json:"day_usd"`
	Prompt float64               `json:"prompt_tokens"`

	minute  []time.Time
	path    string
	logLine func(string)
}

// NewSpeedBoard loads or initializes a SpeedBoard persisted under dataDir.
func NewSpeedBoard(dataDir string, dailyUSD float64, maxPerMin, maxPerDay int) *SpeedBoard {
	if dailyUSD <= 0 {
		dailyUSD = DefaultDailyUSD
	}
	if maxPerMin <= 0 {
		maxPerMin = DefaultMaxPerMinute
	}
	if maxPerDay <= 0 {
		maxPerDay = DefaultMaxPerDay
	}
	b := &SpeedBoard{
		DailyUSD:     dailyUSD,
		MaxPerMinute: maxPerMin,
		MaxPerDay:    maxPerDay,
		Prov:         map[string]*ProvSpeed{},
		logLine:      func(string) {},
	}
	if dataDir != "" {
		b.path = filepath.Join(dataDir, "providers.json")
		if data, err := os.ReadFile(b.path); err == nil {
			_ = json.Unmarshal(data, b)
		}
		if b.Prov == nil {
			b.Prov = map[string]*ProvSpeed{}
		}
	}
	return b
}

// Allow checks per-minute and daily call/USD limits before issuing a paid call.
func (b *SpeedBoard) Allow(now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	day := now.UTC().Format("2006-01-02")
	if b.Day != day {
		b.Day, b.DayN, b.DayUSD = day, 0, 0
	}
	cutoff := now.Add(-time.Minute)
	kept := b.minute[:0]
	for _, t := range b.minute {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	b.minute = kept
	if len(b.minute) >= b.MaxPerMinute {
		return fmt.Errorf("voice rate limit: %d calls/min reached", b.MaxPerMinute)
	}
	if b.DayN >= b.MaxPerDay {
		return fmt.Errorf("voice daily limit: %d calls/day reached", b.MaxPerDay)
	}
	if b.DayUSD >= b.DailyUSD {
		return fmt.Errorf("voice daily budget reached ($%.2f)", b.DailyUSD)
	}
	b.minute = append(b.minute, now)
	b.DayN++
	return nil
}

// Record records a completed call's provider speed and USD cost.
func (b *SpeedBoard) Record(tag string, ttft, tps, costUSD float64, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	day := now.UTC().Format("2006-01-02")
	if b.Day != day {
		b.Day, b.DayN, b.DayUSD = day, 0, 0
	}
	b.DayUSD += costUSD
	if tag != "" {
		p := b.Prov[tag]
		if p == nil {
			p = &ProvSpeed{}
			b.Prov[tag] = p
		}
		if p.TTFT == 0 {
			p.TTFT, p.TPS = ttft, tps
		} else {
			p.TTFT = 0.7*p.TTFT + 0.3*ttft
			if tps > 0 {
				p.TPS = 0.7*p.TPS + 0.3*tps
			}
		}
		p.Fail = 0
		p.At = now
	}
	if b.path != "" {
		if data, err := json.MarshalIndent(b, "", "  "); err == nil {
			_ = WriteAtomic(b.path, data)
		}
	}
}

// TopProviders returns up to n fastest healthy provider tags ordered by
// estimated latency for a typical spoken line.
func (b *SpeedBoard) TopProviders(n int) []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	type item struct {
		tag   string
		score float64
	}
	var items []item
	for tag, p := range b.Prov {
		if p.Fail >= 3 || p.TTFT <= 0 {
			continue
		}
		gen := 0.0
		if p.TPS > 0 {
			gen = speedTokens / p.TPS
		}
		score := p.TTFT + gen
		if math.IsNaN(score) || math.IsInf(score, 0) {
			continue
		}
		items = append(items, item{tag: tag, score: score})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].score < items[j].score })
	if len(items) > n {
		items = items[:n]
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.tag
	}
	return out
}
