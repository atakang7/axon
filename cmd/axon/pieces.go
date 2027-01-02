package main

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp/piece"
)

// A program comes with the launcher's own release, on first use. Beside it a
// .tag file says which release it is from, so looking costs nothing.

const getWithin = 5 * time.Minute

// pieceAsset is a program's file in a release.
func pieceAsset(name string) string {
	return fmt.Sprintf("axon-%s_%s_%s.gz", name, runtime.GOOS, runtime.GOARCH)
}

// ensure is where the program called name is, got first if it isn't here in
// this release.
func ensure(name string) (string, error) {
	self, err := executable()
	if err != nil {
		return "", err
	}
	at := piece.Path(self, name)
	_, missing := os.Stat(at)
	if !released.MatchString(piece.Version) {
		if missing != nil {
			return "", fmt.Errorf("axon-%s is not beside this axon, which is no release: build all of them with go build -o %s ./cmd/...", name, filepath.Dir(self))
		}
		return at, nil
	}
	if missing == nil && tagOf(at) == piece.Version {
		return at, nil
	}
	fmt.Fprintf(os.Stderr, "axon: getting axon-%s %s...\n", name, piece.Version)
	ctx, cancel := context.WithTimeout(context.Background(), getWithin)
	defer cancel()
	client := &http.Client{}
	rel, err := releaseOf(ctx, client, piece.Version)
	if err == nil {
		var new string
		if new, err = fetchPiece(ctx, client, rel, name, at); err == nil {
			err = putPiece(at, new, rel.TagName)
		}
	}
	if err != nil && missing == nil {
		fmt.Fprintf(os.Stderr, "axon: no newer axon-%s, going on with the one here: %v\n", name, err)
		return at, nil
	}
	if err != nil {
		return "", fmt.Errorf("get axon-%s: %w", name, err)
	}
	return at, nil
}

// releaseOf is the release called tag.
func releaseOf(ctx context.Context, client *http.Client, tag string) (*releaseInfo, error) {
	url := releaseAPIURL()
	if base, ok := strings.CutSuffix(url, "/releases/latest"); ok && !strings.Contains(url, "/repos/") {
		return releaseAt(base+"/releases/download/"+tag+"/", tag), nil
	}
	rel, err := fetchLatestRelease(ctx, client, url)
	if err == nil && rel.TagName != tag {
		err = fmt.Errorf("the release there is %s, not %s", rel.TagName, tag)
	}
	return rel, err
}

// fetchPiece downloads a program, checks it, and returns where it is until it
// takes the place of the one at at.
func fetchPiece(ctx context.Context, client *http.Client, rel *releaseInfo, name, at string) (string, error) {
	asset := pieceAsset(name)
	from, sums := rel.url(asset), rel.url("checksums.txt")
	if from == "" || sums == "" {
		return "", fmt.Errorf("release %s has no %s", rel.TagName, asset)
	}
	packed := fmt.Sprintf("%s.new.%d.gz", at, os.Getpid())
	defer os.Remove(packed)
	got, err := downloadFile(ctx, client, from, packed)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", asset, err)
	}
	want, err := fetchChecksum(ctx, client, sums, asset)
	if err != nil {
		return "", fmt.Errorf("verify checksum: %w", err)
	}
	if !strings.EqualFold(want, got) {
		return "", fmt.Errorf("sha256 mismatch for %s", asset)
	}
	new := strings.TrimSuffix(packed, ".gz")
	if err := unpack(packed, new); err != nil {
		_ = os.Remove(new)
		return "", fmt.Errorf("unpack %s: %w", asset, err)
	}
	return new, nil
}

func unpack(packed, to string) error {
	in, err := os.Open(packed)
	if err != nil {
		return err
	}
	defer in.Close()
	z, err := gzip.NewReader(in)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(z, updateDownloadLimit))
	if err == nil && n == updateDownloadLimit {
		err = errors.New("it is too large")
	}
	return errors.Join(err, out.Close())
}

func putPiece(at, new, tag string) error {
	if err := atomicSwapBinary(at, new); err != nil {
		_ = os.Remove(new)
		return err
	}
	return os.WriteFile(at+".tag", []byte(tag+"\n"), 0o644)
}

func tagOf(at string) string {
	b, _ := os.ReadFile(at + ".tag")
	return strings.TrimSpace(string(b))
}

// here are the programs beside the launcher at exe.
func here(exe string) []string {
	return slices.DeleteFunc(slices.Clone(piece.All), func(name string) bool {
		_, err := os.Stat(piece.Path(exe, name))
		return err != nil
	})
}

// stage downloads the programs that are here from rel. put has them take their
// places; drop forgets them.
func stage(ctx context.Context, client *http.Client, rel *releaseInfo, exe string) (put func() error, drop func(), err error) {
	names := here(exe)
	news, errs := make([]string, len(names)), make([]error, len(names))
	each(names, func(i int, name string) {
		news[i], errs[i] = fetchPiece(ctx, client, rel, name, piece.Path(exe, name))
	})
	drop = func() {
		for _, f := range news {
			if f != "" {
				_ = os.Remove(f)
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		drop()
		return nil, nil, err
	}
	return func() error {
		for i, name := range names {
			if err := putPiece(piece.Path(exe, name), news[i], rel.TagName); err != nil {
				return fmt.Errorf("axon-%s: %w", name, err)
			}
		}
		return nil
	}, drop, nil
}

// getCmd gets programs, or brings those that are here to this release.
func getCmd(names []string) error {
	for _, name := range names {
		if !slices.Contains(piece.All, name) {
			return fmt.Errorf("there is no axon-%s; there are %s", name, strings.Join(piece.All, ", "))
		}
	}
	if len(names) == 0 {
		self, err := executable()
		if err != nil {
			return err
		}
		names = here(self)
	}
	errs := make([]error, len(names))
	each(names, func(i int, name string) { _, errs[i] = ensure(name) })
	return errors.Join(errs...)
}

// each does all of them at once.
func each(names []string, do func(i int, name string)) {
	var all sync.WaitGroup
	for i, name := range names {
		all.Go(func() { do(i, name) })
	}
	all.Wait()
}
