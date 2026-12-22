package desk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// BrowserBridge talks directly to Axon's persistent local Chrome Extension Hub
// (127.0.0.1:19335) over HTTP so Voice can list tabs, open/focus URLs, control
// YouTube / YouTube Music playback, set 4K quality, adjust player volume, and
// verify live <video>/<audio> DOM playback state in <50ms without spawning a
// heavy background coding agent.
type BrowserBridge struct {
	HubURL  string
	HTTP    *http.Client
	Desktop DesktopController // fallback for opening URLs when Chrome extension is offline
}

// NewBrowserBridge constructs a BrowserBridge pointing at 127.0.0.1:19335 (or AXON_CHROME_HUB_PORT).
func NewBrowserBridge(desktop DesktopController) *BrowserBridge {
	port := strings.TrimSpace(os.Getenv("AXON_CHROME_HUB_PORT"))
	if port == "" {
		port = "19335"
	}
	return &BrowserBridge{
		HubURL:  "http://127.0.0.1:" + port,
		HTTP:    &http.Client{Timeout: 12 * time.Second},
		Desktop: desktop,
	}
}

// Connected reports whether the Chrome Extension Hub is reachable and has an
// active Chrome extension WebSocket connection.
func (b *BrowserBridge) Connected(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.HubURL+"/status", nil)
	if err != nil {
		return false
	}
	resp, err := b.client().Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	var st struct {
		OK                 bool `json:"ok"`
		ExtensionConnected bool `json:"extensionConnected"`
	}
	return json.NewDecoder(resp.Body).Decode(&st) == nil && st.OK && st.ExtensionConnected
}

// Call invokes any Chrome extension command ("list_pages", "new_page",
// "navigate_page", "focus_tab", "select_page", "evaluate_script", "click") directly.
func (b *BrowserBridge) Call(ctx context.Context, command string, params map[string]any, timeoutMs int) (json.RawMessage, error) {
	if timeoutMs <= 0 {
		timeoutMs = 8000
	}
	if params == nil {
		params = map[string]any{}
	}
	payload, _ := json.Marshal(map[string]any{
		"command":   command,
		"params":    params,
		"timeoutMs": timeoutMs,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.HubURL+"/call", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("chrome hub unreachable (%s): %w", b.HubURL, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	var env struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("chrome hub invalid JSON: %s", string(raw))
	}
	if !env.OK {
		return nil, errors.New(env.Error)
	}
	return env.Result, nil
}

// OpenURL opens url in Chrome via the extension hub, falling back cleanly to
// the OS default browser via DesktopController if the extension isn't connected.
func (b *BrowserBridge) OpenURL(ctx context.Context, targetURL string) (string, error) {
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		return "", errors.New("url is required")
	}
	if !strings.Contains(targetURL, "://") {
		targetURL = schemeFor(targetURL) + targetURL
	}
	if res, err := b.Call(ctx, "new_page", map[string]any{"url": targetURL}, 10000); err == nil {
		b, _ := json.Marshal(map[string]any{"opened_via": "chrome_extension", "url": targetURL, "result": res})
		return string(b), nil
	} else if late := net.Error(nil); ctx.Err() != nil || strings.Contains(err.Error(), "timed out") || errors.As(err, &late) && late.Timeout() {
		// Chrome got the request, so opening it again could show the page twice.
		return "", fmt.Errorf("chrome did not confirm in time; %s may already be open: %w", targetURL, err)
	}
	if b.Desktop != nil {
		if err := b.Desktop.OpenTarget(targetURL); err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]string{"opened_via": "os_default_browser", "url": targetURL})
		return string(b), nil
	}
	return "", errors.New("chrome extension offline and no desktop launcher configured")
}

// schemeFor picks http for this computer and the home network, whose servers
// rarely have a certificate, and https for the rest.
func schemeFor(address string) string {
	host, _, _ := strings.Cut(address, "/")
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".local") || ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
		return "http://"
	}
	return "https://"
}

// page is a tab Axon may use: its own group only, never the user's other tabs.
type page struct {
	id       int
	selected bool
}

var pageRe = regexp.MustCompile(`(?m)^\s*pageId=(\d+)( \[selected\])?`)

// pages lists Axon's tabs, the one used last first.
func (b *BrowserBridge) pages(ctx context.Context) ([]page, error) {
	res, err := b.Call(ctx, "list_pages", nil, 6000)
	if err != nil {
		return nil, err
	}
	var out []page
	for _, m := range pageRe.FindAllStringSubmatch(textOf(res), -1) {
		id, _ := strconv.Atoi(m[1])
		p := page{id: id, selected: m[2] != ""}
		if p.selected {
			out = append([]page{p}, out...)
		} else {
			out = append(out, p)
		}
	}
	return out, nil
}

// textOf is what a command said: the extension answers {"text": "..."}.
func textOf(res json.RawMessage) string {
	var said struct{ Text string }
	if json.Unmarshal(res, &said) == nil && said.Text != "" {
		return said.Text
	}
	return string(res)
}

// onPage names a tab the way the extension does. 0 is the one used last.
func onPage(tab int, params map[string]any) map[string]any {
	if params == nil {
		params = map[string]any{}
	}
	if tab > 0 {
		params["pageId"] = tab
	}
	return params
}

// media is what a tab's player is doing, as measured on the page.
type media struct {
	Page       int    `json:"tab_id,omitempty"`
	Found      bool   `json:"found"`
	Playing    bool   `json:"playing"` // its time moves on
	Muted      bool   `json:"muted"`
	Volume     int    `json:"volume_percent"`
	Title      string `json:"title,omitempty"`
	URL        string `json:"url,omitempty"`
	At         int    `json:"current_time"`
	Duration   int    `json:"duration"`
	Height     int    `json:"video_height,omitempty"`
	Fullscreen bool   `json:"fullscreen,omitempty"`
	Note       string `json:"note,omitempty"`
}

// findPlayer is the page's player: the one that plays, else one that could.
const findPlayer = `const all = Array.from(document.querySelectorAll('video, audio'));
	const el = all.find(m => !m.paused) || all.find(m => m.duration > 0 || m.src || m.currentSrc) || all[0];`

// lookAtMedia does one thing to the player, then watches whether it plays.
// Only "find" takes the player's word for it: it is about which tab, now.
const lookAtMedia = `async () => {
	const action = %q, vol = %d;
	` + findPlayer + `
	const page = { title: document.title, url: location.href };
	if (!el) {
		if (action === 'press') { // YouTube Music and Spotify make their player on the first press
			const btn = document.querySelector('#play-pause-button, .ytp-play-button, [aria-label="Play"], [data-testid="control-button-playpause"]');
			if (btn) btn.click();
		}
		return JSON.stringify({ found: false, ...page });
	}
	if (vol >= 0 && vol <= 100) { el.volume = vol / 100; el.muted = vol === 0; }
	if (action === 'pause') el.pause();
	if (action === 'play') {
		el.muted = false;
		try { await Promise.race([el.play(), new Promise(r => setTimeout(r, 400))]); } catch (e) { /* not without a person's click */ }
	}
	if (action === 'max_quality') {
		const yt = document.getElementById('movie_player');
		const levels = yt && yt.getAvailableQualityLevels && yt.setPlaybackQualityRange && yt.getAvailableQualityLevels();
		if (levels && levels.length) yt.setPlaybackQualityRange(levels[0], levels[0]);
	}
	const from = el.currentTime;
	const find = action === 'find';
	if (!el.paused && !find) await new Promise(r => setTimeout(r, 350));
	return JSON.stringify({ found: true, ...page, playing: !el.paused && (find || el.currentTime !== from), muted: el.muted,
		volume_percent: Math.round(el.volume * 100), current_time: Math.round(el.currentTime),
		duration: Number.isFinite(el.duration) ? Math.round(el.duration) : 0, video_height: el.videoHeight || 0,
		fullscreen: Boolean(document.fullscreenElement) });
}`

func (b *BrowserBridge) look(ctx context.Context, tab int, action string, vol int) (media, error) {
	res, err := b.Call(ctx, "evaluate_script", onPage(tab, map[string]any{"function": fmt.Sprintf(lookAtMedia, action, vol)}), 6000)
	if err != nil {
		return media{}, err
	}
	m := media{}
	if err := json.Unmarshal([]byte(textOf(res)), &m); err != nil {
		return media{}, fmt.Errorf("the page gave no clear answer: %w", err)
	}
	m.Page = tab
	return m, nil
}

// player finds the tab the user means: the one that plays, else the one used
// last that could. "Pause the music" must work after another page was opened.
func (b *BrowserBridge) player(ctx context.Context, tab int) (media, error) {
	tabs := []page{{id: tab}}
	if tab <= 0 {
		var err error
		if tabs, err = b.pages(ctx); err != nil {
			return media{}, err
		}
	}
	if len(tabs) == 0 {
		return media{Note: "Axon has no tab open"}, nil
	}
	best := media{}
	var firstErr error
	for i, t := range tabs[:min(len(tabs), 12)] {
		m, err := b.look(ctx, t.id, "find", -1)
		if err != nil { // a page of the browser itself, or one that hangs
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if m.Playing {
			return m, nil
		}
		if i == 0 || best.Page == 0 || (m.Found && !best.Found) {
			best = m
		}
	}
	if best.Page == 0 {
		return best, firstErr
	}
	return best, nil
}

// MediaControl works the player in one of Axon's tabs (YouTube, YouTube Music,
// Spotify Web and so on) and says what it really does afterwards.
func (b *BrowserBridge) MediaControl(ctx context.Context, action string, volumePercent int, tabID int) (string, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	m, err := b.player(ctx, tabID)
	if err != nil {
		return "", err
	}
	if action == "toggle" {
		action = map[bool]string{true: "pause", false: "play"}[m.Playing]
	}
	note := m.Note
	switch {
	case m.Page == 0:
	case action == "play" && !m.Playing:
		if !m.Found {
			if _, err = b.look(ctx, m.Page, "press", -1); err != nil {
				return "", err
			}
			time.Sleep(700 * time.Millisecond)
		}
		// The extension presses play the way a person would, which pages insist on.
		// That takes two seconds, so first the quick way: often it is enough.
		if m, err = b.look(ctx, m.Page, "play", volumePercent); err != nil {
			return "", err
		}
		if m.Playing {
			break
		}
		res, err := b.Call(ctx, "play_media", onPage(m.Page, nil), 12000)
		if err != nil {
			return "", err
		}
		if m, err = b.look(ctx, m.Page, "", volumePercent); err != nil {
			return "", err
		}
		if !m.Playing {
			note = textOf(res)
		}
	case action == "fullscreen" && m.Found:
		// A page may only fill the screen when it is in front and was just used.
		if _, err := b.Call(ctx, "focus_tab", onPage(m.Page, nil), 5000); err != nil {
			return "", err
		}
		fill := `(async () => { ` + findPlayer + `
			const box = document.querySelector('#movie_player, .html5-video-player') || el;
			try { await box.requestFullscreen(); return 'ok'; } catch (e) { return String(e.message || e); } })()`
		if _, err := b.Call(ctx, "cdp", map[string]any{"tabId": m.Page, "method": "Runtime.evaluate",
			"params": map[string]any{"expression": fill, "userGesture": true, "awaitPromise": true}}, 6000); err != nil {
			return "", err
		}
		if m, err = b.look(ctx, m.Page, "", volumePercent); err != nil {
			return "", err
		}
		if !m.Fullscreen {
			note = "the page did not go fullscreen"
		}
	case m.Found:
		if m, err = b.look(ctx, m.Page, action, volumePercent); err != nil {
			return "", err
		}
	}
	if !m.Found && note == "" {
		note = "no player in Axon's tabs"
	}
	if !m.Found {
		note += "; for sound from the user's own tabs or apps use pc_audio"
	}
	m.Note = note
	out, _ := json.Marshal(m)
	return string(out), nil
}

func (b *BrowserBridge) client() *http.Client {
	if b.HTTP != nil {
		return b.HTTP
	}
	return http.DefaultClient
}
