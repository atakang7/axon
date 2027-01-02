module github.com/atakang7/axon/e2e

go 1.26.2

require (
	github.com/atakang7/axon/acp v0.0.0
	github.com/atakang7/axon/agents/coder v0.0.0
	github.com/atakang7/axon/agents/voice v0.0.0
	github.com/atakang7/axon/apps/desktop v0.0.0
	github.com/atakang7/axon/apps/mobile v0.0.0
	github.com/atakang7/axon/apps/terminal v0.0.0
	github.com/atakang7/axon/apps/voice v0.0.0
	github.com/atakang7/axon/daemon v0.0.0
	github.com/atakang7/axon/launcher v0.0.0
	github.com/atakang7/axon/plugs v0.0.0
	github.com/atakang7/axon/runtime v0.0.0
	github.com/atakang7/axon/tools/chrome v0.0.0
	github.com/atakang7/axon/tools/pchelper v0.0.0
)

require (
	github.com/atotto/clipboard v0.1.4 // indirect
	github.com/aymanbagabas/go-osc52/v2 v2.0.1 // indirect
	github.com/charmbracelet/bubbles v1.0.1 // indirect
	github.com/charmbracelet/bubbletea v1.3.11 // indirect
	github.com/charmbracelet/colorprofile v0.4.1 // indirect
	github.com/charmbracelet/lipgloss v1.1.1 // indirect
	github.com/charmbracelet/x/ansi v0.12.0 // indirect
	github.com/charmbracelet/x/cellbuf v0.0.15 // indirect
	github.com/charmbracelet/x/term v0.2.2 // indirect
	github.com/clipperhouse/displaywidth v0.11.0 // indirect
	github.com/clipperhouse/uax29/v2 v2.7.0 // indirect
	github.com/erikgeiser/coninput v0.0.0-20211004153227-1c3628e74d0f // indirect
	github.com/lucasb-eyer/go-colorful v1.4.1 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/mattn/go-localereader v0.0.1 // indirect
	github.com/mattn/go-runewidth v0.0.27 // indirect
	github.com/muesli/ansi v0.0.0-20230316100256-276c6243b2f6 // indirect
	github.com/muesli/cancelreader v0.2.2 // indirect
	github.com/muesli/termenv v0.16.0 // indirect
	github.com/rivo/uniseg v0.4.7 // indirect
	github.com/sahilm/fuzzy v0.1.1 // indirect
	github.com/xo/terminfo v0.0.0-20220910002029-abceb7e1c41e // indirect
	golang.org/x/sys v0.51.0 // indirect
	golang.org/x/text v0.45.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	mvdan.cc/sh/v3 v3.15.0 // indirect
)

replace (
	github.com/atakang7/axon/acp => ../acp
	github.com/atakang7/axon/agents/coder => ../agents/coder
	github.com/atakang7/axon/agents/voice => ../agents/voice
	github.com/atakang7/axon/apps/desktop => ../apps/desktop
	github.com/atakang7/axon/apps/mobile => ../apps/mobile
	github.com/atakang7/axon/apps/terminal => ../apps/terminal
	github.com/atakang7/axon/apps/voice => ../apps/voice
	github.com/atakang7/axon/daemon => ../daemon
	github.com/atakang7/axon/launcher => ../launcher
	github.com/atakang7/axon/plugs => ../plugs
	github.com/atakang7/axon/runtime => ../runtime
	github.com/atakang7/axon/tools/chrome => ../tools/chrome
	github.com/atakang7/axon/tools/pchelper => ../tools/pchelper
)
