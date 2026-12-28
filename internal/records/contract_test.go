package records

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// shelf is a pretend database that keeps the files it is given.
func shelf(t *testing.T) Sink {
	t.Helper()
	var mu sync.Mutex
	files := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		ask := r.URL.Query()
		switch q := ask.Get("query"); {
		case strings.HasPrefix(q, "INSERT INTO ailog.files"):
			for sc := bufio.NewScanner(r.Body); sc.Scan(); {
				var row map[string]string
				if err := json.Unmarshal(sc.Bytes(), &row); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				files[row["path"]] = row["body"]
			}
		case strings.HasPrefix(q, "SELECT DISTINCT path"):
			for name := range files {
				if strings.HasPrefix(name, ask.Get("param_p")) {
					_, _ = io.WriteString(w, name+"\n")
				}
			}
		case strings.HasPrefix(q, "SELECT body FROM ailog.files"):
			_, _ = io.WriteString(w, files[ask.Get("param_p")])
		default:
			http.Error(w, "not asked in this test: "+q, http.StatusNotImplemented)
		}
	}))
	t.Cleanup(srv.Close)
	return ClickHouseSink{URL: srv.URL}
}

func repository(t *testing.T) Sink {
	t.Helper()
	dir := t.TempDir()
	bare, seed := filepath.Join(dir, "r.git"), filepath.Join(dir, "seed")
	for _, a := range [][]string{
		{"init", "-q", "--bare", "-b", "main", bare},
		{"clone", "-q", bare, seed},
		{"-C", seed, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", seed, "push", "-q", "origin", "HEAD:main"},
	} {
		if out, err := exec.Command("git", a...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	return GitSink{URL: bare, Cache: filepath.Join(dir, "clone")}
}

// Whatever place the user picks, it keeps the same promises.
func TestEveryPlaceKeepsTheSamePromises(t *testing.T) {
	places := map[string]func(*testing.T) Sink{
		"folder":     func(t *testing.T) Sink { return FSSink{Root: t.TempDir()} },
		"repository": repository,
		"database":   shelf,
		"away":       func(t *testing.T) Sink { return newFallbackSink(failSink{}, "x", t.TempDir()) },
		"below":      func(t *testing.T) Sink { return prefixSink{"runs/", FSSink{Root: t.TempDir()}} },
	}
	for name, open := range places {
		t.Run(name, func(t *testing.T) {
			ctx, s := context.Background(), open(t)
			if got, err := s.List(ctx, ""); err != nil || len(got) != 0 {
				t.Fatalf("a new place lists %v, %v", got, err)
			}
			if got, err := s.Get(ctx, "a/none.json"); err == nil {
				t.Errorf("a file that was never kept reads as %q without an error", got)
			}
			for _, data := range []string{"first", "second \"ışık\"\n\tline\\"} {
				if err := s.Put(ctx, "a/1.json", []byte(data)); err != nil {
					t.Fatal(err)
				}
				if got, err := s.Get(ctx, "a/1.json"); err != nil || string(got) != data {
					t.Errorf("kept %q, read back %q, %v", data, got, err)
				}
			}
			many := map[string][]byte{}
			for i := range 20 {
				many[fmt.Sprintf("b/%02d.json", i)] = []byte(fmt.Sprint("n", i))
			}
			if err := PutAll(ctx, s, many); err != nil {
				t.Fatal(err)
			}
			got, err := s.List(ctx, "b/")
			if err != nil || len(got) != len(many) {
				t.Fatalf("b/ lists %v, %v", got, err)
			}
			for _, n := range got {
				if data, err := s.Get(ctx, n); err != nil || string(data) != string(many[n]) {
					t.Errorf("%s reads %q, %v; want %q", n, data, err, many[n])
				}
			}
			all, err := s.List(ctx, "")
			if err != nil || len(all) != len(many)+1 || !slices.Contains(all, "a/1.json") {
				t.Errorf("everything lists %v, %v", all, err)
			}
		})
	}
}

// Many talks end at once, and each one is there afterwards.
func TestManyAtOnceAllArrive(t *testing.T) {
	for name, s := range map[string]Sink{"folder": FSSink{Root: t.TempDir()}, "database": shelf(t), "away": newFallbackSink(failSink{}, "x", t.TempDir())} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			var wg sync.WaitGroup
			for i := range 40 {
				wg.Go(func() {
					if err := s.Put(ctx, fmt.Sprintf("r/%d.json", i), []byte("x")); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			if got, err := s.List(ctx, "r/"); err != nil || len(got) != 40 {
				t.Errorf("%d of 40 arrived, %v", len(got), err)
			}
		})
	}
}
