module github.com/atakang7/axon/agents/coder

go 1.26.2

require (
	github.com/atakang7/axon/acp v0.0.0
	github.com/atakang7/axon/plugs v0.0.0
	github.com/atakang7/axon/runtime v0.0.0
)

replace (
	github.com/atakang7/axon/acp => ../../acp
	github.com/atakang7/axon/plugs => ../../plugs
	github.com/atakang7/axon/runtime => ../../runtime
)

require gopkg.in/yaml.v3 v3.0.1

require golang.org/x/sys v0.51.0 // indirect
