package config

import (
	"embed"
	"strings"
)

// CoderFS embeds Coder's own axon.yaml manifest and prompt files so Coder
// always starts from its manifest file rather than hardcoded runtime prompts.
//
//go:embed coder/*
var CoderFS embed.FS

//go:embed coder/coder.md
var rawCoderPrompt string

// DefaultSystemPrompt is Coder's role text, loaded from coder/coder.md.
var DefaultSystemPrompt = strings.TrimRight(strings.ReplaceAll(rawCoderPrompt, "\r\n", "\n"), "\n")
