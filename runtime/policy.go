package axon

import (
	"errors"
	"fmt"
	"slices"
)

// ErrPolicy is returned when a request falls outside the injected Policy.
var ErrPolicy = errors.New("axon: refused by policy")

// Policy is what the deployer allows. axon holds no values of its own: an
// empty list allows anything, a non-empty list allows only its entries.
type Policy struct {
	Models    []string `yaml:"models"`
	Providers []string `yaml:"providers"` // routes (e.g. OpenRouter provider slugs)
	Budget    Budget   `yaml:"budget"`    // daily spend caps per agent; see meter.go
}

// Active reports whether any rule is set.
func (p Policy) Active() bool { return len(p.Models) > 0 || len(p.Providers) > 0 }

// Check refuses a model or route the policy does not list. When providers are
// listed, an unrouted request is refused too: the upstream would pick one.
func (p Policy) Check(model, route string) error {
	if len(p.Models) > 0 && !slices.Contains(p.Models, model) {
		return fmt.Errorf("%w: model %q not in %v", ErrPolicy, model, p.Models)
	}
	if len(p.Providers) > 0 && !slices.Contains(p.Providers, route) {
		return fmt.Errorf("%w: provider %q not in %v", ErrPolicy, route, p.Providers)
	}
	return nil
}
