package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2"
)

// signInSite stands in for OpenRouter: it gives a key for the code "yes" to
// whoever began the sign-in, and to nobody else.
func signInSite(t *testing.T) (base string, visit func(link string) url.Values) {
	var challenge string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Code     string `json:"code"`
			Verifier string `json:"code_verifier"`
			Method   string `json:"code_challenge_method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		sum := sha256.Sum256([]byte(in.Verifier))
		if r.URL.Path == "/api/v1/key" {
			if r.Header.Get("Authorization") != "Bearer sk-or-mine" {
				http.Error(w, "User not found.", http.StatusUnauthorized)
			}
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/auth/keys" || in.Code != "yes" || in.Method != "S256" ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
			http.Error(w, "no", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"key":"sk-or-mine"}`))
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func(link string) url.Values {
		u, err := url.Parse(link)
		if err != nil || u.Path != "/auth" {
			t.Errorf("not a sign-in page: %s", link)
		}
		challenge = u.Query().Get("code_challenge")
		return u.Query()
	}
}

func freshHome(t *testing.T) string {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("AppData", dir)
	for _, k := range []string{"AXON_ENV", "AXON_CONFIG", "OPENROUTER_API_KEY", "LLM_PROVIDER", "LLM_MODEL"} {
		t.Setenv(k, "")
	}
	t.Chdir(dir)
	return dir
}

func TestOneButtonMakesAxonReady(t *testing.T) {
	freshHome(t)
	if _, _, err := loadConfigs(""); !notSetUp(err) {
		t.Fatalf("a new computer passes for set up: %v", err)
	}
	base, visit := signInSite(t)
	page := make(chan string, 1)
	authorize := func(link string) error {
		back := visit(link).Get("callback_url")
		go func() {
			resp, err := http.Get(back + "?code=yes")
			if err != nil {
				page <- err.Error()
				return
			}
			defer resp.Body.Close()
			b := make([]byte, 2000)
			n, _ := resp.Body.Read(b)
			page <- string(b[:n])
		}()
		return nil
	}
	if err := makeReady(context.Background(), base, authorize, strings.NewReader(""), func(string) {}); err != nil {
		t.Fatal(err)
	}
	if p := <-page; !strings.Contains(p, "close this tab") {
		t.Errorf("the browser shows %q", p)
	}
	cfg, settings, err := loadConfigs("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := settings.NewFreeFirstClient(cfg.Provider, cfg.ModelName); err != nil || settings.Providers["openrouter"].APIKey != "sk-or-mine" {
		t.Errorf("%v %+v", err, settings.Providers)
	}
	if fi, err := os.Stat(axon.EnvPath()); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("others can read the key: %v %v", fi, err)
	}
	never := func(string) error { t.Error("asked to sign in twice"); return errors.New("no") }
	if err := makeReady(context.Background(), base, never, strings.NewReader(""), func(string) {}); err != nil {
		t.Error(err)
	}
}

func TestSigningInWithoutABrowserHere(t *testing.T) {
	freshHome(t)
	base, visit := signInSite(t)
	var said string
	say := func(s string) {
		said = s
		if q := visit(s[strings.Index(s, "http"):]); q.Has("callback_url") {
			t.Error("the code goes to a computer without a browser")
		}
	}
	none := func(string) error { return errors.New("no desktop") }
	if err := makeReady(context.Background(), base, none, strings.NewReader("yes\n"), say); err != nil || openRouterKey() != "sk-or-mine" {
		t.Errorf("%v after %q", err, said)
	}
}

// A key can be deleted or replaced on OpenRouter's side.
func TestAKeyThatNoLongerWorksIsReplaced(t *testing.T) {
	freshHome(t)
	base, visit := signInSite(t)
	if err := axon.SaveSecret(axon.EnvPath(), keyName, "sk-or-gone"); err != nil {
		t.Fatal(err)
	}
	none := func(string) error { return errors.New("no desktop") }
	say := func(s string) { visit(s[strings.Index(s, "http"):]) }
	if err := makeReady(context.Background(), "http://127.0.0.1:1", none, strings.NewReader("yes\n"), say); err != nil || openRouterKey() != "sk-or-gone" {
		t.Errorf("%v: a key was thrown away because the network was", err)
	}
	if err := makeReady(context.Background(), base, none, strings.NewReader("yes\n"), say); err != nil || openRouterKey() != "sk-or-mine" {
		t.Errorf("%v, the key is %q", err, openRouterKey())
	}
}

func TestARefusedSignInLeavesNothing(t *testing.T) {
	dir := freshHome(t)
	base, visit := signInSite(t)
	none := func(string) error { return errors.New("no desktop") }
	say := func(s string) { visit(s[strings.Index(s, "http"):]) }
	if err := makeReady(context.Background(), base, none, strings.NewReader("wrong\n"), say); err == nil {
		t.Error("a wrong code was accepted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := makeReady(ctx, base, func(string) error { return nil }, strings.NewReader(""), func(string) {}); err == nil {
		t.Error("nobody signed in, and it went on")
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "axon")); len(left) > 0 {
		t.Errorf("left %v", left)
	}
}

func TestTheUsersOwnFilesStay(t *testing.T) {
	dir := freshHome(t)
	at := filepath.Join(dir, ".env")
	for before, after := range map[string]string{
		"":                                "OPENROUTER_API_KEY=new\n",
		"# mine\nOTHER=1\n":               "# mine\nOTHER=1\nOPENROUTER_API_KEY=new\n",
		"export OPENROUTER_API_KEY=\nA=b": "A=b\nOPENROUTER_API_KEY=new\n",
	} {
		if err := os.WriteFile(at, []byte(before), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := axon.SaveSecret(at, keyName, "new"); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.ReadFile(at); string(got) != after {
			t.Errorf("%q became %q", before, got)
		}
	}
	// Their own broken settings are shown to them, never replaced.
	if err := os.MkdirAll(filepath.Dir(axon.ConfigPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(axon.ConfigPath(), []byte("provider: ollama\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := loadConfigs(""); err == nil || notSetUp(err) {
		t.Errorf("%v", err)
	}
}
