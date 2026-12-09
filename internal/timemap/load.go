package timemap

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// cacheVersion changes whenever parsing changes, so stale results are redone.
const cacheVersion = 2

type cacheEntry struct {
	Size  int64 `json:"size"`
	MTime int64 `json:"mtime"`
	Run   *Run  `json:"run"`
}

type cacheFile struct {
	Version int                    `json:"version"`
	Files   map[string]*cacheEntry `json:"files"`
}

// DefaultDir is where TraceLog writes traces.
func DefaultDir() string {
	dir, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "cortex", "trace")
}

// parseFile is ParseFile; a variable so a test can make one file fail.
var parseFile = ParseFile

// LoadDir parses every trace in dir modified since `since`, reusing results
// cached in cachePath for files that did not change. cachePath may be "".
func LoadDir(dir string, since time.Time, cachePath string) ([]*Run, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	cache := &cacheFile{Version: cacheVersion, Files: map[string]*cacheEntry{}}
	if cachePath != "" {
		if b, err := os.ReadFile(cachePath); err == nil {
			var c cacheFile
			if json.Unmarshal(b, &c) == nil && c.Version == cacheVersion && c.Files != nil {
				cache = &c
			}
		}
	}

	type job struct {
		name string
		info os.FileInfo
	}
	var jobs []job
	var runs []*Run
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().Before(since) {
			continue
		}
		if c, ok := cache.Files[e.Name()]; ok && c.Size == info.Size() && c.MTime == info.ModTime().UnixNano() && c.Run != nil {
			runs = append(runs, c.Run)
			continue
		}
		jobs = append(jobs, job{e.Name(), info})
	}

	var mu sync.Mutex
	ch := make(chan job)
	var wg sync.WaitGroup
	for w := 0; w < max(1, runtime.NumCPU()-1); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range ch {
				r, err := parseFile(filepath.Join(dir, j.name))
				if err != nil {
					continue
				}
				mu.Lock()
				runs = append(runs, r)
				cache.Files[j.name] = &cacheEntry{Size: j.info.Size(), MTime: j.info.ModTime().UnixNano(), Run: r}
				mu.Unlock()
			}
		}()
	}
	for _, j := range jobs {
		ch <- j
	}
	close(ch)
	wg.Wait()

	if cachePath != "" && len(jobs) > 0 {
		if b, err := json.Marshal(cache); err == nil {
			_ = os.MkdirAll(filepath.Dir(cachePath), 0o755)
			tmp := cachePath + ".tmp"
			if os.WriteFile(tmp, b, 0o644) == nil {
				_ = os.Rename(tmp, cachePath)
			}
		}
	}

	sort.Slice(runs, func(i, j int) bool { return runs[i].Start.Before(runs[j].Start) })
	return runs, nil
}
