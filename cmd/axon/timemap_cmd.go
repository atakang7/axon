package main

import (
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/timemap"
)

//go:embed timemap.html
var timemapHTML string

// timemapCmd is `axon timemap [-days N] [-o file] [-no-open] [-json] [dir]`:
// a heatmap of where active time and tokens went across past runs, built
// only from the traces TraceLog already wrote.
func timemapCmd(args []string) error {
	fs := flag.NewFlagSet("timemap", flag.ContinueOnError)
	days := fs.Int("days", 30, "include traces modified in the last N days (0 = all)")
	out := fs.String("o", "", "write the HTML here (default: the trace cache dir)")
	noOpen := fs.Bool("no-open", false, "do not open the report in a browser")
	jsonOut := fs.Bool("json", false, "print the parsed runs as JSON instead")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return fmt.Errorf("usage: axon timemap [-days N] [-o file] [-no-open] [-json] [dir]")
	}
	if *days < 0 {
		return fmt.Errorf("-days must be >= 0 (0 = all)")
	}
	dir := timemap.DefaultDir()
	if fs.NArg() == 1 {
		dir = fs.Arg(0)
	}
	if dir == "" {
		return fmt.Errorf("no trace dir")
	}
	since := time.Time{}
	if *days > 0 {
		since = time.Now().AddDate(0, 0, -*days)
	}
	cache := filepath.Join(filepath.Dir(dir), "timemap-cache.json")
	t0 := time.Now()
	runs, err := timemap.LoadDir(dir, since, cache)
	if err != nil {
		return err
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(runs)
	}
	data, err := json.Marshal(map[string]any{
		"generated":  time.Now().Format(time.RFC3339),
		"categories": timemap.Categories,
		"runs":       runs,
	})
	if err != nil {
		return err
	}
	// Keep the data from closing the script tag.
	page := strings.Replace(timemapHTML, "/*__DATA__*/null", strings.ReplaceAll(string(data), "</", `<\/`), 1)
	path := *out
	if path == "" {
		path = filepath.Join(filepath.Dir(dir), "timemap.html")
	}
	if err := os.WriteFile(path, []byte(page), 0o644); err != nil {
		return err
	}
	fmt.Printf("%d runs parsed in %s → %s\n", len(runs), time.Since(t0).Round(time.Millisecond), path)
	if !*noOpen {
		openInBrowser(path)
	}
	return nil
}

func openInBrowser(path string) {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	case "darwin":
		c = exec.Command("open", path)
	default:
		c = exec.Command("xdg-open", path)
	}
	_ = c.Start()
}
