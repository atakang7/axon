package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

// RuntimeEnv is the single typed boundary for all operational AXON_*
// environment variables. Loading through LoadRuntimeEnv keeps env parsing
// out of core runtime packages and makes every knob trivially testable.
type RuntimeEnv struct {
	App                string
	Referer            string
	Mode               string
	Model              string
	MemoryPath         string
	EnvToken           string
	ClickHouseUser     string
	ClickHousePassword string
	VoiceID            string
	VoiceDailyUSD      float64
	HedgeDelay         *time.Duration // nil = unset (use default); 0 = disabled
	TimeBudget         time.Duration
	Offline            bool
	NoAutoUpdate       bool
	NoRGInstall        bool
	NoExplorer         bool
	Brother            bool
}

// LoadEnv reads RuntimeEnv from the current process environment.
func LoadEnv() RuntimeEnv {
	return LoadRuntimeEnv(os.LookupEnv)
}

// LoadRuntimeEnv parses RuntimeEnv from lookup (e.g. os.LookupEnv or a map
// lookup in tests).
func LoadRuntimeEnv(lookup func(string) (string, bool)) RuntimeEnv {
	get := func(k string) string {
		if lookup == nil {
			return ""
		}
		v, _ := lookup(k)
		return strings.TrimSpace(v)
	}
	isOne := func(k string) bool {
		v := strings.ToLower(get(k))
		return v == "1" || v == "true" || v == "yes"
	}

	env := RuntimeEnv{
		App:                get("AXON_APP"),
		Referer:            get("AXON_REFERER"),
		Mode:               get("AXON_MODE"),
		Model:              get("AXON_MODEL"),
		MemoryPath:         get("AXON_MEMORY"),
		EnvToken:           get("AXON_ENVD_TOKEN"),
		ClickHouseUser:     get("AXON_CLICKHOUSE_USER"),
		ClickHousePassword: get("AXON_CLICKHOUSE_PASSWORD"),
		VoiceID:            get("AXON_VOICE_ID"),
		Offline:            isOne("AXON_OFFLINE"),
		NoAutoUpdate:       isOne("AXON_NO_AUTO_UPDATE"),
		NoRGInstall:        get("AXON_NO_RG_INSTALL") != "",
		NoExplorer:         isOne("AXON_NO_EXPLORER"),
		Brother:            isOne("AXON_BROTHER"),
	}
	if lookup != nil {
		if raw, ok := lookup("AXON_HEDGE_MS"); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 {
				d := time.Duration(n) * time.Millisecond
				env.HedgeDelay = &d
			}
		}
	}
	if n, err := strconv.Atoi(get("AXON_TIME_BUDGET")); err == nil && n > 0 {
		env.TimeBudget = time.Duration(n) * time.Second
	}
	if v, err := strconv.ParseFloat(get("AXON_VOICE_DAILY_USD"), 64); err == nil && v > 0 {
		env.VoiceDailyUSD = v
	}
	return env
}
