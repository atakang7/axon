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
		return fmt.Sprintf(`{"opened_via":"chrome_extension","url":%q,"result":%s}`, targetURL, string(res)), nil
	} else if late := net.Error(nil); ctx.Err() != nil || strings.Contains(err.Error(), "timed out") || errors.As(err, &late) && late.Timeout() {
		// Chrome got the request, so opening it again could show the page twice.
		return "", fmt.Errorf("chrome did not confirm in time; %s may already be open: %w", targetURL, err)
	}
	if b.Desktop != nil {
		if err := b.Desktop.OpenTarget(targetURL); err != nil {
			return "", err
		}
		return fmt.Sprintf(`{"opened_via":"os_default_browser","url":%q}`, targetURL), nil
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

// MediaControl manipulates and inspects HTML5 <video>/<audio> players (YouTube,
// YouTube Music, Spotify Web, Vimeo, etc.) in the selected Chrome tab and returns
// verified DOM playback state.
func (b *BrowserBridge) MediaControl(ctx context.Context, action string, volumePercent int, tabID int) (string, error) {
	if tabID > 0 {
		_, _ = b.Call(ctx, "select_page", map[string]any{"pageIdx": tabID, "tabId": tabID}, 4000)
	}
	js := fmt.Sprintf(`() => {
		const action = %q;
		const vol = %d;
		const media = Array.from(document.querySelectorAll('video, audio'));
		const el = media.find(m => m.duration > 0 || m.src || m.currentSrc) || media[0];
		if (!el) {
			// Try YouTube Music / Spotify play button if media tag isn't mounted yet.
			const playBtn = document.querySelector('#play-pause-button, .ytp-play-button, [aria-label="Play"], [data-testid="control-button-playpause"]');
			if (playBtn && (action === 'play' || action === 'toggle')) playBtn.click();
			return { found: false, title: document.title, url: location.href, clickedButton: Boolean(playBtn) };
		}
		if (vol >= 0 && vol <= 100) {
			el.volume = vol / 100;
			el.muted = (vol === 0);
		}
		if (action === 'play') { el.muted = false; el.play(); }
		else if (action === 'pause') { el.pause(); }
		else if (action === 'toggle') { el.paused ? el.play() : el.pause(); }
		else if (action === 'fullscreen') {
			const player = document.querySelector('#movie_player, .html5-video-player') || el;
			if (player.requestFullscreen) player.requestFullscreen().catch(() => {});
		} else if (action === 'max_quality') {
			const yt = document.getElementById('movie_player');
			if (yt && typeof yt.getAvailableQualityLevels === 'function' && typeof yt.setPlaybackQualityRange === 'function') {
				const levels = yt.getAvailableQualityLevels();
				if (levels && levels.length > 0) {
					yt.setPlaybackQualityRange(levels[0], levels[0]);
				}
			}
		}
		return {
			found: true,
			title: document.title,
			url: location.href,
			paused: el.paused,
			muted: el.muted,
			volume_percent: Math.round(el.volume * 100),
			current_time: Math.round(el.currentTime),
			duration: Math.round(el.duration || 0),
			video_height: el.videoHeight || 0
		};
	}`, strings.ToLower(strings.TrimSpace(action)), volumePercent)

	params := map[string]any{"function": js}
	if tabID > 0 {
		params["tabId"] = tabID
	}
	res, err := b.Call(ctx, "evaluate_script", params, 6000)
	if err != nil {
		return "", err
	}
	return string(res), nil
}

func (b *BrowserBridge) client() *http.Client {
	if b.HTTP != nil {
		return b.HTTP
	}
	return http.DefaultClient
}
