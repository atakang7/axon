package cli

import "os"

// hasDesktop reports whether someone could be sitting at this machine.
func hasDesktop() bool { return os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != "" }
