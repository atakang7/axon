package extension

import _ "embed"

// MentorBridge is the single source of truth for mentor-bridge.cjs,
// embedded directly by the Go binary without keeping a duplicate copy.
//
//go:embed mentor-bridge.cjs
var MentorBridge []byte
