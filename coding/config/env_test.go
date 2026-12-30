package config

import (
	"testing"
	"time"
)

func TestLoadRuntimeEnv(t *testing.T) {
	vals := map[string]string{
		"AXON_APP":                 "cli",
		"AXON_REFERER":             "https://example.org",
		"AXON_HEDGE_MS":            "0",
		"AXON_TIME_BUDGET":         "120",
		"AXON_OFFLINE":             "1",
		"AXON_NO_AUTO_UPDATE":      "true",
		"AXON_CLICKHOUSE_USER":     "bot",
		"AXON_CLICKHOUSE_PASSWORD": "pw",
	}
	env := LoadRuntimeEnv(func(k string) (string, bool) {
		v, ok := vals[k]
		return v, ok
	})
	if env.App != "cli" || env.Referer != "https://example.org" {
		t.Fatalf("app/referer = %q / %q", env.App, env.Referer)
	}
	if env.HedgeDelay == nil || *env.HedgeDelay != 0 {
		t.Fatalf("HedgeDelay = %v, want 0", env.HedgeDelay)
	}
	if env.TimeBudget != 120*time.Second {
		t.Fatalf("TimeBudget = %v, want 120s", env.TimeBudget)
	}
	if !env.Offline || !env.NoAutoUpdate {
		t.Fatalf("Offline=%v NoAutoUpdate=%v", env.Offline, env.NoAutoUpdate)
	}
	if env.ClickHouseUser != "bot" || env.ClickHousePassword != "pw" {
		t.Fatalf("clickhouse creds = %q / %q", env.ClickHouseUser, env.ClickHousePassword)
	}
}
