// Package update puts a newer release where this axon stands. Whatever goes
// wrong on the way, a whole program stands there: the old one or the new one.
// The program before it is kept until the new one has proved itself.
package update

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/atomicfile"
)

// Page is where the latest release is found. It is the release page, not the
// API: GitHub allows only 60 API calls an hour, which a check every minute
// would use up.
const Page = "https://github.com/atakang7/axon/releases/latest"

const largestDownload = 128 << 20

// Options say what to update and from where.
type Options struct {
	URL       string // the release page, or an address that answers like GitHub's API
	Version   string // the version that is running
	Exe       string // the program to replace
	State     string // the file that remembers the last check; "" remembers nothing
	CheckOnly bool
	Force     bool // also the same version, or one that failed before
	Client    *http.Client
	Try       func(ctx context.Context, program string) error // whether a program runs; nil is Runs
	Found     func()                                          // called once a newer release is about to be downloaded
}

// Result is how an update ended.
type Result struct {
	Swapped bool // a newer program stands there now
	Text    string
}

type memory struct {
	LastCheck     time.Time `json:"last_check"`
	FailedVersion string    `json:"failed_version,omitempty"`
	LastUpdatedTo string    `json:"last_updated_to,omitempty"`
}

type release struct {
	Tag    string `json:"tag_name"`
	Assets []file `json:"assets"`
}

type file struct {
	Name string `json:"name"`
	URL  string `json:"browser_download_url"`
}

// errPicked ends an update during which the user picked a version.
var errPicked = errors.New("you picked another version meanwhile")

// Run installs the latest release if it is newer than the one there.
func Run(ctx context.Context, o Options) (Result, error) {
	if o.Client == nil {
		o.Client = &http.Client{} // no limit for the whole: ask ends what stands still
	}
	if o.Try == nil {
		o.Try = Runs
	}
	rel, err := latest(ctx, o.Client, o.URL)
	past := recall(o.State)
	past.LastCheck = time.Now().UTC()
	keep(o.State, past)
	switch {
	case err != nil:
		return Result{}, fmt.Errorf("update: check latest release: %w", err)
	case rel.Tag == "":
		return Result{Text: "axon: no published releases found"}, nil
	case !o.Force && !Older(o.Version, rel.Tag):
		return Result{Text: fmt.Sprintf("axon %s is already up to date", o.Version)}, nil
	case o.CheckOnly:
		return Result{Text: fmt.Sprintf("axon: update available %s -> %s (run `axon update`)", o.Version, rel.Tag)}, nil
	case !o.Force && past.FailedVersion == rel.Tag:
		return Result{Text: fmt.Sprintf("axon: skipping %s (it did not run here earlier; pass --force to retry)", rel.Tag)}, nil
	}
	picked := Held(o.Exe)
	free, err := alone(ctx, o.Exe)
	if err != nil {
		return Result{}, fmt.Errorf("update: %w", err)
	}
	defer free()
	done := func(to string) Result {
		return Result{Swapped: true, Text: fmt.Sprintf("axon updated: %s -> %s (verified)", o.Version, to)}
	}
	// Another axon may have done it while this one waited.
	if there := versionOf(ctx, o.Exe); !o.Force && there != "" && Older(o.Version, there) && !Older(there, rel.Tag) {
		return done(there), nil
	}
	if o.Found != nil {
		o.Found()
	}
	next, err := fetch(ctx, o, rel)
	if next != "" {
		defer os.Remove(next) // gone already once it is in place
	}
	if err != nil {
		return Result{}, err
	}
	if err := o.Try(ctx, next); err != nil {
		if !errors.Is(err, ErrSlowStart) { // a busy computer says nothing about the release
			failed(o.State, rel.Tag)
		}
		return Result{}, fmt.Errorf("update: %s does not run here (%w); kept %s", rel.Tag, err, o.Version)
	}
	// The user's own choice may have come in while the release did.
	if now := Held(o.Exe); now != "" && now != picked {
		return Result{}, fmt.Errorf("update: %w", errPicked)
	}
	if there := versionOf(ctx, o.Exe); !o.Force && there != "" && !Older(there, rel.Tag) {
		return Result{Swapped: Older(o.Version, there), Text: fmt.Sprintf("axon %s is already in place", there)}, nil
	}
	fresh, err := keepBefore(o.Exe)
	if err != nil {
		return Result{}, fmt.Errorf("update: keep %s to go back to: %w", o.Version, err)
	}
	if err := Swap(o.Exe, next); err != nil {
		if fresh {
			_ = os.Remove(before(o.Exe))
		}
		return Result{}, fmt.Errorf("update: swap binary: %w", err)
	}
	_ = os.Remove(o.Exe + ".hold")
	past = recall(o.State)
	past.FailedVersion, past.LastUpdatedTo = "", rel.Tag
	keep(o.State, past)
	return done(rel.Tag), nil
}

// fetch downloads the release next to the program, whole and as published.
func fetch(ctx context.Context, o Options, rel release) (string, error) {
	name := Asset(runtime.GOOS, runtime.GOARCH)
	var program, sums string
	for _, a := range rel.Assets {
		switch a.Name {
		case name:
			program = a.URL
		case "checksums.txt":
			sums = a.URL
		}
	}
	if program == "" {
		return "", fmt.Errorf("update: release %s has no asset %q", rel.Tag, name)
	}
	if sums == "" {
		return "", fmt.Errorf("update: release %s has no checksums.txt to verify checksum with", rel.Tag)
	}
	want, err := checksum(ctx, o.Client, sums, name)
	if err != nil {
		return "", fmt.Errorf("update: verify checksum: %w", err)
	}
	next := fmt.Sprintf("%s.new.%d", o.Exe, os.Getpid())
	got, err := download(ctx, o.Client, program, next)
	if err != nil {
		return next, fmt.Errorf("update: download %s: %w", name, err)
	}
	if !strings.EqualFold(want, got) {
		// Damaged on the way: that says nothing about the release, so the next check gets it again.
		return next, fmt.Errorf("update: sha256 mismatch for %s (got %s, want %s); kept %s", name, got, want, o.Version)
	}
	return next, nil
}

// Latest is the tag of the latest release, or "" when there is none.
func Latest(ctx context.Context, client *http.Client, url string) (string, error) {
	rel, err := latest(ctx, client, url)
	return rel.Tag, err
}

func latest(ctx context.Context, client *http.Client, url string) (release, error) {
	page := strings.HasSuffix(url, "/releases/latest") && !strings.Contains(url, "/repos/")
	method := http.MethodGet
	if page {
		method = http.MethodHead
	}
	resp, err := ask(ctx, client, method, url)
	if err != nil {
		return release{}, err
	}
	defer resp.Body.Close()
	var rel release
	if !page {
		err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel)
		return rel, err
	}
	// The page redirects to the latest tag; the files' addresses follow from it.
	_, tag, ok := strings.Cut(resp.Request.URL.Path, "/releases/tag/")
	if !ok {
		return rel, nil // no release yet
	}
	rel.Tag = tag
	for _, name := range []string{Asset(runtime.GOOS, runtime.GOARCH), "checksums.txt"} {
		rel.Assets = append(rel.Assets, file{name, strings.TrimSuffix(url, "latest") + "download/" + tag + "/" + name})
	}
	return rel, nil
}

// patience is how long a server may send nothing at all. The whole download
// has no limit of its own: a slow line would never get a release.
var patience = 30 * time.Second

var errStill = errors.New("the server stopped sending")

func ask(ctx context.Context, client *http.Client, method, url string) (*http.Response, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		cancel(nil)
		return nil, err
	}
	req.Header.Set("User-Agent", "axon-updater")
	still := time.AfterFunc(patience, func() { cancel(errStill) })
	resp, err := client.Do(req)
	if err == nil && resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		err = fmt.Errorf("http %d", resp.StatusCode)
	}
	if err != nil {
		still.Stop()
		cancel(nil)
		return nil, err
	}
	resp.Body = &flow{resp.Body, ctx, cancel, still}
	return resp, nil
}

// flow is an answer that ends once nothing came for as long as patience.
type flow struct {
	io.ReadCloser
	ctx    context.Context
	cancel context.CancelCauseFunc
	still  *time.Timer
}

func (f *flow) Read(p []byte) (int, error) {
	n, err := f.ReadCloser.Read(p)
	if err != nil && context.Cause(f.ctx) == errStill {
		return n, errStill
	}
	f.still.Reset(patience)
	return n, err
}

func (f *flow) Close() error {
	f.still.Stop()
	f.cancel(nil)
	return f.ReadCloser.Close()
}

func download(ctx context.Context, client *http.Client, url, dst string) (string, error) {
	resp, err := ask(ctx, client, http.MethodGet, url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, largestDownload))
	if err == nil {
		err = f.Sync() // else a power cut after the swap can leave an empty program
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return hex.EncodeToString(h.Sum(nil)), err
}

func checksum(ctx context.Context, client *http.Client, url, name string) (string, error) {
	resp, err := ask(ctx, client, http.MethodGet, url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 256<<10))
	for sc.Scan() {
		if f := strings.Fields(sc.Text()); len(f) >= 2 && strings.TrimPrefix(f[1], "*") == name {
			return f[0], nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("asset %q not listed in checksums.txt", name)
}

// firstStart is how long a new release may take to say its version. A virus
// scanner reads a program it has never seen before letting it start, which
// takes seconds on a busy Windows computer.
var firstStart = 30 * time.Second

// ErrSlowStart means the new release was not given enough time. It is tried
// again, where one that fails by itself is not.
var ErrSlowStart = errors.New("the new release did not start in time")

// Runs proves that a program is an axon that starts. It asks no model: an
// update must also go in while the AI can't be reached.
func Runs(ctx context.Context, program string) error {
	ctx, cancel := context.WithTimeout(ctx, firstStart)
	defer cancel()
	out, err := sayVersion(ctx, program)
	if ctx.Err() != nil {
		return fmt.Errorf("-version: %w", ErrSlowStart)
	}
	if err != nil {
		return fmt.Errorf("-version failed: %w (%s)", err, out)
	}
	if !strings.Contains(strings.ToLower(out), "axon") {
		return fmt.Errorf("-version output unexpected: %q", out)
	}
	return nil
}

func sayVersion(ctx context.Context, program string) (string, error) {
	cmd := exec.CommandContext(ctx, program, "-version")
	cmd.Env = append(os.Environ(), "AXON_NO_AUTO_UPDATE=1")
	cmd.WaitDelay = time.Second
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// versionOf is the version of the program that stands there, or "" when it
// can't say.
func versionOf(ctx context.Context, program string) string {
	ctx, cancel := context.WithTimeout(ctx, firstStart)
	defer cancel()
	out, err := sayVersion(ctx, program)
	if err != nil {
		return ""
	}
	for _, word := range strings.Fields(out) {
		if versions.MatchString(word) {
			return word
		}
	}
	return ""
}

var versions = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(-[^+]+)?`)

// Older reports whether version cur comes before release rel. A build of an
// untagged commit is stamped v2.17.19-0.<date>-<commit>: newer than v2.17.18,
// older than v2.17.19. So it moves to the next release and never back to the
// last one. A version that cannot be read ("dev") counts as older.
func Older(cur, rel string) bool {
	c, r := versions.FindStringSubmatch(cur), versions.FindStringSubmatch(rel)
	if c == nil || r == nil {
		return Plain(cur) != Plain(rel)
	}
	for i := 1; i <= 3; i++ {
		a, _ := strconv.Atoi(c[i])
		b, _ := strconv.Atoi(r[i])
		if a != b {
			return a < b
		}
	}
	return c[4] != "" && r[4] == ""
}

// Plain is a version without its "v".
func Plain(v string) string { return strings.TrimPrefix(strings.TrimSpace(v), "v") }

// Asset is the name of the program in a release.
func Asset(goos, goarch string) string {
	ext := ""
	if goos == "windows" {
		ext = ".exe"
	}
	return fmt.Sprintf("axon_%s_%s%s", goos, goarch, ext)
}

// Held is the version the user deliberately picked for this program in the
// UI's version list, or "". It sits next to the program, as <axon>.hold, and an
// update that the user asks for removes it.
func Held(exe string) string {
	b, err := os.ReadFile(exe + ".hold")
	if err != nil {
		return ""
	}
	return Plain(string(b))
}

func recall(path string) memory {
	var m memory
	if path != "" {
		if b, err := atomicfile.Read(path); err == nil {
			_ = json.Unmarshal(b, &m)
		}
	}
	return m
}

func keep(path string, m memory) {
	if path == "" {
		return
	}
	if b, err := json.MarshalIndent(m, "", "  "); err == nil {
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = atomicfile.Write(path, append(b, '\n'), 0o644)
	}
}

func failed(state, tag string) {
	m := recall(state)
	m.FailedVersion = tag
	keep(state, m)
}
