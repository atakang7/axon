package axon

import (
	"encoding/json"
	"testing"
)

func TestSleepBlock(t *testing.T) {
	for cmd, want := range map[string]bool{
		`sleep 180`:                          true,
		`go build && sleep 30 && curl x`:     true,
		`Start-Sleep -Seconds 20`:            true,
		`timeout /t 60`:                      true,
		`sleep 2`:                            false,
		`for i in 1 2 3; do sleep 0.5; done`: false,
		`go test ./...`:                      false,
		`timeout 30 go test ./...`:           false,
	} {
		raw, _ := json.Marshal(map[string]string{"command": cmd})
		if got := sleepBlock("bash", raw) != ""; got != want {
			t.Errorf("%q: blocked=%v want %v", cmd, got, want)
		}
	}
}
