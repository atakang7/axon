// Package notify sends native desktop notifications on Windows, macOS, and Linux.
package notify

import (
	"os/exec"
	"runtime"
	"strings"
)

// Send posts a best-effort native OS notification asynchronously.
func Send(title, body string) {
	title = sanitize(title)
	body = sanitize(body)
	if title == "" && body == "" {
		return
	}
	go func() {
		switch runtime.GOOS {
		case "windows":
			sendWindows(title, body)
		case "darwin":
			sendDarwin(title, body)
		default:
			sendLinux(title, body)
		}
	}()
}

func sanitize(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:197] + "..."
	}
	return s
}

func sendWindows(title, body string) {
	// Use WinRT ToastNotificationManager with XML escaping via PowerShell.
	script := `
[Windows.UI.Notifications.ToastNotificationManager, Windows.UI.Notifications, ContentType = WindowsRuntime] > $null
[Windows.Data.Xml.Dom.XmlDocument, Windows.Data.Xml.Dom.XmlDocument, ContentType = WindowsRuntime] > $null
$xml = New-Object Windows.Data.Xml.Dom.XmlDocument
$xml.LoadXml('<toast><visual><binding template="ToastText02"><text id="1"></text><text id="2"></text></binding></visual></toast>')
$nodes = $xml.GetElementsByTagName('text')
$nodes.Item(0).AppendChild($xml.CreateTextNode($env:AXON_NOTIFY_TITLE)) > $null
$nodes.Item(1).AppendChild($xml.CreateTextNode($env:AXON_NOTIFY_BODY)) > $null
$toast = [Windows.UI.Notifications.ToastNotification]::new($xml)
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier('Axon Desktop').Show($toast)
`
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", script)
	cmd.Env = append(cmd.Environ(), "AXON_NOTIFY_TITLE="+title, "AXON_NOTIFY_BODY="+body)
	_ = cmd.Run()
}

func sendDarwin(title, body string) {
	t := strings.ReplaceAll(strings.ReplaceAll(title, `\`, `\\`), `"`, `\"`)
	b := strings.ReplaceAll(strings.ReplaceAll(body, `\`, `\\`), `"`, `\"`)
	_ = exec.Command("osascript", "-e", `display notification "`+b+`" with title "`+t+`"`).Run()
}

func sendLinux(title, body string) {
	_ = exec.Command("notify-send", "--app-name=Axon Desktop", title, body).Run()
}
