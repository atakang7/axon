package axon

import "encoding/json"

func (a *Agent) clearBrowserHosts() {
	a.browserGuard.Reset()
}

func (a *Agent) noteBrowserURL(name string, raw json.RawMessage) {
	a.browserGuard.NoteBrowserURL(name, raw)
}

func (a *Agent) browserShellBlock(name string, raw json.RawMessage) string {
	return a.browserGuard.CheckShell(name, raw)
}
