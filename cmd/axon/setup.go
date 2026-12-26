package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/atakang7/axon/v2"
	"github.com/atakang7/axon/v2/internal/atomicfile"
	"github.com/atakang7/axon/v2/internal/config"
	"github.com/atakang7/axon/v2/internal/desk"
)

// Setting Axon up is one command and one button: the browser opens, the user
// allows Axon to use their OpenRouter account, and the key comes back by
// itself. Nobody edits a file.

const (
	keyName     = "OPENROUTER_API_KEY"
	signInLimit = 10 * time.Minute

	firstConfig = `# Every setting: https://atakang7.github.io/axon/configuration/yaml/
provider: openrouter
model: deepseek/deepseek-v3.2

providers:
  openrouter:
    base_url: https://openrouter.ai/api
    api_key: ${OPENROUTER_API_KEY}
    models:
      deepseek/deepseek-v3.2:
`

	signedInPage = `<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width"><title>Axon</title>
<body style="font:20px system-ui;display:grid;place-items:center;height:90vh;text-align:center;color-scheme:light dark"><p>Axon is connected.<br>You can close this tab.`
)

// signIn gets the user's own key. open shows a page to the user; when it
// cannot, they open the link anywhere and type the code it shows.
func signIn(ctx context.Context, base string, open func(string) error, typed io.Reader, say func(string)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, signInLimit)
	defer cancel()
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return "", err
	}
	verifier := base64.RawURLEncoding.EncodeToString(secret)
	sum := sha256.Sum256([]byte(verifier))
	page := func(back string) string {
		q := url.Values{"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}}
		if back != "" {
			q.Set("callback_url", back)
		}
		return base + "/auth?" + q.Encode()
	}

	codes := make(chan string, 1)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := r.URL.Query().Get("code")
		if code == "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, signedInPage)
		select {
		case codes <- code:
		default:
		}
	})}
	go func() { _ = srv.Serve(l) }()
	defer func() { // the page may still be on its way to the browser
		done, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(done)
	}()

	here := page(fmt.Sprintf("http://localhost:%d/", l.Addr().(*net.TCPAddr).Port))
	if open(here) == nil {
		say("Your browser is opening. Press Authorize there, and come back.\nNothing opened? Use this link: " + here)
	} else {
		say("Open this link on any device, press Authorize, and paste the code it shows:\n" + page(""))
		go func() {
			line, _ := bufio.NewReader(typed).ReadString('\n')
			if line = strings.TrimSpace(line); line != "" {
				codes <- line
			}
		}()
	}
	select {
	case <-ctx.Done():
		return "", errors.New("nobody signed in. Run axon setup to try again")
	case code := <-codes:
		return keyFor(ctx, base, code, verifier)
	}
}

// keyFor trades the code the sign-in gave for the key.
func keyFor(ctx context.Context, base, code, verifier string) (string, error) {
	body, _ := json.Marshal(map[string]string{"code": code, "code_verifier": verifier, "code_challenge_method": "S256"})
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/auth/keys", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("OpenRouter can't be reached right now: %w", err)
	}
	defer resp.Body.Close()
	var got struct {
		Key string `json:"key"`
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&got)
	if resp.StatusCode != http.StatusOK || err != nil || got.Key == "" || strings.ContainsAny(got.Key, "\r\n") {
		return "", fmt.Errorf("OpenRouter didn't accept the sign-in (%s). Run axon setup to try again", resp.Status)
	}
	return got.Key, nil
}

// saveKey puts the key in the credentials file and leaves the rest of it alone.
func saveKey(path, key string) error {
	old, err := atomicfile.Read(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimRight(string(old), "\r\n"), "\n") {
		name, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "export "), "=")
		if strings.TrimSpace(name) != keyName && (line != "" || len(lines) > 0) {
			lines = append(lines, line)
		}
	}
	lines = append(lines, keyName+"="+key)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Write(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

// makeReady fills in what is missing for Axon to work, and touches nothing
// that is there. It asks for a sign-in only when there is no key that works.
func makeReady(ctx context.Context, base string, open func(string) error, typed io.Reader, say func(string)) error {
	key := openRouterKey()
	_, err := os.Stat(axon.EnvPath())
	if key == "" || refused(ctx, base, key) {
		if key, err = signIn(ctx, base, open, typed, say); err != nil {
			return err
		}
		err = os.ErrNotExist
	}
	if err != nil {
		if err := saveKey(axon.EnvPath(), key); err != nil {
			return err
		}
	}
	if _, err := os.Stat(axon.ConfigPath()); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(axon.ConfigPath()), 0o700); err != nil {
			return err
		}
		return atomicfile.Write(axon.ConfigPath(), []byte(firstConfig), 0o600)
	}
	return nil
}

// refused is whether OpenRouter says it doesn't know the key. Not reaching it
// says nothing about the key.
func refused(ctx context.Context, base, key string) bool {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/key", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusUnauthorized
}

func openForUser(link string) error {
	if !desk.HasDesktop() {
		return errors.New("no desktop here")
	}
	return desk.NewPlatformDesktop().OpenTarget(link)
}

// setupHere is makeReady with this machine's browser and terminal.
func setupHere(ctx context.Context) error {
	return makeReady(ctx, strings.TrimSuffix(openRouterURL(), "/api/v1"), openForUser, os.Stdin, func(s string) { fmt.Println(s) })
}

// setupCmd is `axon setup`: ready to use, now and after every login.
func setupCmd(args []string) error {
	if len(args) > 0 {
		return errors.New("usage: axon setup")
	}
	_, _ = config.Load("") // moves the settings of an old version into place
	if err := setupHere(context.Background()); err != nil {
		return err
	}
	if _, _, err := loadConfigs(""); err != nil {
		return err
	}
	fmt.Println("Axon is connected to your account.")
	if opts, err := parseEnvFlags(nil); err != nil {
		return err
	} else if _, err := installEnvHere(opts); err != nil {
		fmt.Println("Axon won't start by itself on this computer:", err)
	} else {
		fmt.Println("It starts with this computer from now on. To undo that: axon env uninstall")
	}
	if !desk.HasDesktop() {
		fmt.Println("Type axon in a project to begin.")
		return nil
	}
	err := voiceCmd([]string{"install"})
	if err == nil && runtime.GOOS == "windows" { // elsewhere installing starts it
		err = voiceCmd(nil)
	}
	if err != nil {
		fmt.Println("Voice is off:", err)
	}
	fmt.Println("Say \"connect my phone\" to Axon to have it on your phone too, \"connect my other computer\" for a second one, or type axon in a project.")
	return nil
}

// loadConfigs reads what the agent and the runtime need to start.
func loadConfigs(path string) (config.Config, axon.Settings, error) {
	cfg, err := config.Load(path)
	if errors.Is(err, config.ErrNoModel) {
		err = fmt.Errorf("%w: add provider: and model: to %s", err, axon.ConfigPath())
	}
	if err != nil {
		return cfg, axon.Settings{}, err
	}
	settings, err := axon.Load()
	return cfg, settings, err
}

// notSetUp reports whether Axon was never set up here. Settings that are there
// but wrong are the user's own, and only they can mend them.
func notSetUp(err error) bool {
	if err == nil {
		return false
	}
	_, missing := os.Stat(axon.ConfigPath())
	return errors.Is(missing, os.ErrNotExist)
}

// atTerminal reports whether a person is there to sign in.
func atTerminal() bool {
	return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}
