module github.com/atakang7/axon/daemon

go 1.26.2

require github.com/atakang7/axon/acp v0.0.0

replace github.com/atakang7/axon/acp => ../acp

require (
	golang.org/x/sys v0.51.0
	gopkg.in/yaml.v3 v3.0.1
	mvdan.cc/sh/v3 v3.15.0
)
