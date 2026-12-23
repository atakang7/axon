package runner

import (
	"errors"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

func TestASignedOutAgentSaysWhatToDo(t *testing.T) {
	for why, want := range map[string]string{
		"Invalid API key · Please run /login":      `Claude is signed out on this computer. Run "claude /login" there to sign in`,
		"OAuth token has expired. Run /login":      `Claude is signed out on this computer. Run "claude /login" there to sign in`,
		"no space left on device":                  "claude: no space left on device",
		"cannot open src/login/page.go":            "claude: cannot open src/login/page.go",
		"You've hit your limit · resets 3pm (UTC)": "claude: You've hit your limit · resets 3pm (UTC)",
	} {
		if got := stopped("Claude", "claude /login", why).Error(); got != want {
			t.Errorf("%q became %q, want %q", why, got, want)
		}
		if err := stopped("Claude", "claude /login", why); errors.Is(err, control.ErrSignedOut) != strings.Contains(want, "signed out") {
			t.Errorf("%q: %v waits for a sign-in, or should", why, err)
		}
	}
}
