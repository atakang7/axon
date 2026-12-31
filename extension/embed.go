package extension

import "embed"

// MentorBridge holds mentor-bridge.cjs and the modules it loads, embedded
// directly by the Go binary without keeping a duplicate copy.
//
//go:embed mentor-bridge.cjs mentor-bridge/*.cjs
var MentorBridge embed.FS
