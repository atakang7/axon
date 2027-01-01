package config

import (
	_ "embed"
	"strings"
)

//go:embed coder/agile.md
var rawAgilePrompt string

// AgileSystemPrompt is the role text for agile mode, loaded from coder/agile.md.
var AgileSystemPrompt = strings.TrimRight(strings.ReplaceAll(rawAgilePrompt, "\r\n", "\n"), "\n")
