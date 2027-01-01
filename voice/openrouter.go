package voice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/atakang7/axon/v2/plug/openrouter"
	axon "github.com/atakang7/axon/v2/runtime"
)

const (
	voiceHearModel   = "fish-audio/transcribe-2-pro:free"
	voiceRouteModel  = "deepseek/deepseek-v4.1-flash-1214"
	RouteModel       = voiceRouteModel
	voiceSpeakModel  = "fish-audio/s3-pro:free"
	voiceSpeakRate   = 44100
	voiceDefaultID   = "474887f7949b4d1ab3e626cddf82613a" // Fish library "OS1 Samantha" (warm, husky Scarlett-like voice; AXON_VOICE_ID overrides)
	voiceCaptureRate = 16000
)

func openRouterKey() string {
	if f, err := os.Open(axon.EnvPath()); err == nil {
		defer f.Close()
		s := bufio.NewScanner(f)
		for s.Scan() {
			k, v, ok := strings.Cut(strings.TrimSpace(s.Text()), "=")
			if ok && strings.TrimSpace(k) == "OPENROUTER_API_KEY" {
				return strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
	}
	return axon.String("OPENROUTER_API_KEY")
}

// voiceHTTP keeps one warm connection to OpenRouter for every call.
var voiceHTTP = &http.Client{Transport: &http.Transport{
	MaxIdleConnsPerHost: 4,
	IdleConnTimeout:     90 * time.Second,
	ForceAttemptHTTP2:   true,
}}

// warmHTTP opens the connection (TLS included) so the next real call skips it.
func warmHTTP() {
	req, _ := http.NewRequest("HEAD", openRouterURL()+"/models", nil)
	if resp, err := voiceHTTP.Do(req); err == nil {
		resp.Body.Close()
	}
}

type httpStatusErr struct {
	code  int
	body  string
	after time.Duration
}

func (e *httpStatusErr) Error() string {
	if e.code == 429 {
		return fmt.Sprintf("openrouter quota: retry after %s", e.after)
	}
	return fmt.Sprintf("openrouter %d: %s", e.code, e.body)
}

func statusErr(resp *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	e := &httpStatusErr{code: resp.StatusCode, body: string(msg)}
	if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
		e.after = time.Duration(s) * time.Second
	}
	return e
}

// retryOnce runs fn up to 3 attempts total on transient failures (network, 5xx,
// or 429 with a delay that fits the deadline), with short exponential backoff.
func retryOnce(ctx context.Context, fn func() error) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		err = fn()
		if err == nil || ctx.Err() != nil || attempt == 2 {
			return err
		}
		wait := time.Duration(250*(attempt+1)) * time.Millisecond
		var he *httpStatusErr
		if errors.As(err, &he) {
			switch {
			case he.code == 429 && he.after > 0:
				wait = he.after
			case he.code < 500 && he.code != 429:
				return err
			}
		}
		if dl, ok := ctx.Deadline(); ok && time.Until(dl) < wait+time.Second {
			return err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return err
		}
	}
	return err
}

// openRouterURL is OpenRouter, or a stand-in or proxy that speaks the same API.
func openRouterURL() string {
	return strings.TrimRight(firstNonEmpty(axon.String("AXON_OPENROUTER_URL"), openrouter.DefaultBaseURL), "/")
}

func openRouter(ctx context.Context, key, path, ctype string, body []byte) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(ctx, "POST", openRouterURL()+"/"+path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", ctype)
	openrouter.SetAttribution(req.Header, axon.AppName(), strings.TrimSpace(os.Getenv("AXON_REFERER")))
	resp, err := voiceHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		defer resp.Body.Close()
		return nil, statusErr(resp)
	}
	return resp, nil
}

var speakerTag = regexp.MustCompile(`<\|[^|]*\|>|\[[^\]]*\]`) // speaker and sound tags: <|speaker:0|>, [noise]

var (
	sttFreeCooldownUntil atomic.Int64 // unix nanos until which :free STT is skipped after 429
	ttsFreeCooldownUntil atomic.Int64 // unix nanos until which :free TTS is skipped after 429
)

func paidSibling(model string) (string, bool) {
	if base, ok := strings.CutSuffix(model, ":free"); ok && base != "" {
		return base, true
	}
	return "", false
}

// transcribe turns the clip into text with the speech model, falling back from
// a ":free" variant to its paid sibling if the free endpoint fails.
func transcribe(ctx context.Context, key string, wav []byte) (string, error) {
	return transcribeFile(ctx, key, "clip.wav", wav)
}

// transcribeFile takes any sound file; its name says which kind it is.
func transcribeFile(ctx context.Context, key, name string, sound []byte) (string, error) {
	run := func(model string) (string, error) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		mw.WriteField("model", model)
		fw, _ := mw.CreateFormFile("file", name)
		fw.Write(sound)
		mw.Close()
		var text string
		err := retryOnce(ctx, func() error {
			resp, err := openRouter(ctx, key, "audio/transcriptions", mw.FormDataContentType(), body.Bytes())
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			var out struct {
				Text  string          `json:"text"`
				Error json.RawMessage `json:"error"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
				return err
			}
			if len(out.Error) > 0 && string(out.Error) != "null" { // it can come with a 200
				return fmt.Errorf("openrouter: %s", out.Error)
			}
			text = strings.TrimSpace(speakerTag.ReplaceAllString(out.Text, ""))
			return nil
		})
		return text, err
	}
	if paid, ok := paidSibling(voiceHearModel); ok && time.Now().UnixNano() < sttFreeCooldownUntil.Load() {
		return run(paid)
	}
	text, err := run(voiceHearModel)
	if err != nil && ctx.Err() == nil {
		if paid, ok := paidSibling(voiceHearModel); ok {
			sttFreeCooldownUntil.Store(time.Now().Add(5 * time.Minute).UnixNano())
			log.Printf("axon voice: hearing with %s failed (%v); using %s for 5 minutes", voiceHearModel, err, paid)
			return run(paid)
		}
	}
	return text, err
}

func voiceIDRef() string {
	if v := os.Getenv("AXON_VOICE_ID"); v != "" {
		return v
	}
	return voiceDefaultID
}

// speakStream synthesizes text and hands 16-bit mono PCM at voiceSpeakRate
// to out as it arrives. It retries once if nothing has arrived yet, and falls
// back from a ":free" variant to its paid sibling when the free endpoint fails.
func speakStream(ctx context.Context, key, text string, out func([]byte)) error {
	got := false // once something was heard, starting over would say it twice
	run := func(model string) error {
		body, _ := json.Marshal(map[string]string{"model": model, "voice": voiceIDRef(), "input": text, "response_format": "pcm"})
		attempt := func() error {
			resp, err := openRouter(ctx, key, "audio/speech", "application/json", body)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if strings.Contains(resp.Header.Get("Content-Type"), "json") { // an error, not sound
				return statusErr(resp)
			}
			buf := make([]byte, 8192)
			var odd []byte
			for {
				n, err := resp.Body.Read(buf)
				if n > 0 {
					chunk := append(odd, buf[:n]...)
					even := len(chunk) &^ 1
					odd = append([]byte(nil), chunk[even:]...)
					if even > 0 {
						got = true
						out(append([]byte(nil), chunk[:even]...))
					}
				}
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
			}
		}
		return retryOnce(ctx, func() error {
			if got {
				return errors.New("axon voice: TTS stream interrupted mid-audio")
			}
			return attempt()
		})
	}
	if paid, ok := paidSibling(voiceSpeakModel); ok && time.Now().UnixNano() < ttsFreeCooldownUntil.Load() {
		return run(paid)
	}
	err := run(voiceSpeakModel)
	if err != nil && !got && ctx.Err() == nil {
		if paid, ok := paidSibling(voiceSpeakModel); ok {
			ttsFreeCooldownUntil.Store(time.Now().Add(5 * time.Minute).UnixNano())
			log.Printf("axon voice: speaking with %s failed (%v); using %s for 5 minutes", voiceSpeakModel, err, paid)
			return run(paid)
		}
	}
	return err
}
