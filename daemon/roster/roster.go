// Package roster finds a running agent by what a person calls it.
package roster

import (
	"strconv"
	"strings"

	"github.com/atakang7/axon/v2/acp/home"
)

// Resolve finds an home.Card by exact ID, PID string, or case-insensitive name/project.
func Resolve(cards []home.Card, target string) (home.Card, bool) {
	t := strings.TrimSpace(strings.ToLower(target))
	if t == "" {
		return home.Card{}, false
	}
	for _, c := range cards {
		if strings.ToLower(c.ID) == t || (c.PID > 0 && strconv.Itoa(c.PID) == t) {
			return c, true
		}
	}
	for _, c := range cards {
		if strings.ToLower(c.Name) == t || strings.ToLower(c.Project) == t {
			return c, true
		}
	}
	for _, c := range cards {
		if strings.Contains(strings.ToLower(c.Name), t) || strings.Contains(strings.ToLower(c.Topic), t) {
			return c, true
		}
	}
	return home.Card{}, false
}
