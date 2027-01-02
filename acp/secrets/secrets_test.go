package secrets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecretsStayOutOfWhatIsWritten(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".env")
	if err := os.WriteFile(file, []byte("export SHOP_API_KEY=\"plain words as key\"\nCOLOR=turquoise-blue\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SOME_TOKEN", "from-the-environment")
	clean := Cleaner(file)
	for _, hidden := range []string{
		"plain words as key", "from-the-environment",
		"sk-" + strings.Repeat("a1B2", 6), "ghp_" + strings.Repeat("x9Yz", 6),
	} {
		if got := clean("it said " + hidden + " and went on"); got != "it said [secret] and went on" {
			t.Errorf("%q became %q", hidden, got)
		}
	}
	for _, plain := range []string{"the color is turquoise-blue", "token := parseToken(line)"} {
		if got := clean(plain); got != plain {
			t.Errorf("%q became %q", plain, got)
		}
	}
	// Without a file the shapes are still known.
	if got := Cleaner(file + ".none")("Authorization: Bearer abcdefghij0123456789"); strings.Contains(got, "0123456789") {
		t.Errorf("a bearer token stayed: %q", got)
	}
}
