package session

import (
	"testing"
)

func TestOracleMatchesTheCommandOrTheCommandWithProse(t *testing.T) {
	for _, tc := range []struct {
		command, oracle string
		want            bool
	}{
		{"go test ./...", "go test ./...", true},
		{"go test ./... -v", "go test ./...", true},
		{"cd repo && go test ./...", "go test ./...", true},
		{"go test ./...", "go test ./... run in repo root", true},
		{"go test ./...", "go test ./... -run TestTotal", false},
		{"go test ./...", "go test ./... && go vet ./...", false},
		{"go test ./...", "go test ./... in pkg/shop", false},
		{"go vet ./...", "go test ./...", false},
		{"", "go test ./...", false},
		{"go test ./...", "", false},
	} {
		if got := oracleMatches(tc.command, tc.oracle); got != tc.want {
			t.Errorf("oracleMatches(%q, %q) = %v, want %v", tc.command, tc.oracle, got, tc.want)
		}
	}
}
