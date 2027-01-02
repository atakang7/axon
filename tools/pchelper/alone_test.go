package pchelper

import (
	"os/exec"
	"strings"
	"testing"
)

// Voice sends. If she could reach this package she would have the PC in her own
// hands again and no question would be asked.
func TestVoiceCannotReachThePC(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", "../../voice").CombinedOutput()
	if err != nil {
		t.Skipf("go list: %v\n%s", err, out)
	}
	if strings.Contains(string(out), "axon/v2/tools/pchelper") {
		t.Fatal("voice imports pchelper; send it a message through the daemon instead")
	}
}
