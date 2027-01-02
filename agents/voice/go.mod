module github.com/atakang7/axon/agents/voice

go 1.26.2

require (
	github.com/atakang7/axon/acp v0.0.0
	github.com/atakang7/axon/plugs v0.0.0
	github.com/atakang7/axon/runtime v0.0.0
)

require (
	golang.org/x/sys v0.51.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace (
	github.com/atakang7/axon/acp => ../../acp
	github.com/atakang7/axon/plugs => ../../plugs
	github.com/atakang7/axon/runtime => ../../runtime
)
