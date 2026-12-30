package axon

// env_mirror.go: client-side workspace mirroring around remote env_exec calls.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/env/mirror"
)

func (e *Envs) mirrorManifest(ctx context.Context, addr, ws string) (map[string]mirror.File, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/mirror/manifest?ws="+ws, nil)
	if err != nil {
		return nil, err
	}
	resp, err := e.do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	files := map[string]mirror.File{}
	return files, json.NewDecoder(resp.Body).Decode(&files)
}

func (e *Envs) do(req *http.Request) (*http.Response, error) {
	req.Header.Set("Authorization", "Bearer "+e.Token)
	resp, err := e.client().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, fmt.Errorf("%s %s: %s", req.URL.Host, req.URL.Path, strings.TrimSpace(string(msg)))
	}
	return resp, nil
}

// pushMirror makes the other machine's copy match this project folder and
// returns what both now hold.
func (e *Envs) pushMirror(ctx context.Context, addr, ws string) (map[string]mirror.File, error) {
	local, err := mirror.ScanTree(e.Local)
	if err != nil {
		return nil, err
	}
	remote, err := e.mirrorManifest(ctx, addr, ws)
	if err != nil {
		return nil, err
	}
	var send, gone []string
	for p, f := range local {
		if remote[p] != f {
			send = append(send, p)
		}
	}
	for p := range remote {
		if _, ok := local[p]; !ok {
			gone = append(gone, p)
		}
	}
	if len(send) == 0 && len(gone) == 0 {
		return local, nil
	}
	var buf bytes.Buffer
	if err := mirror.WriteTar(&buf, e.Local, send, gone); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/mirror/in?ws="+ws, &buf)
	if err != nil {
		return nil, err
	}
	resp, err := e.do(req)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	return local, nil
}

// pullMirror brings back what a command changed in the other machine's copy:
// new and changed files, and files it removed.
func (e *Envs) pullMirror(ctx context.Context, addr, ws string, before map[string]mirror.File) error {
	remote, err := e.mirrorManifest(ctx, addr, ws)
	if err != nil {
		return err
	}
	var want []string
	for p, f := range remote {
		if before[p] != f {
			want = append(want, p)
		}
	}
	for p := range before {
		if _, ok := remote[p]; !ok {
			if full, err := mirror.SafeJoin(e.Local, p); err == nil {
				os.Remove(full)
			}
		}
	}
	if len(want) == 0 {
		return nil
	}
	body, _ := json.Marshal(map[string]any{"ws": ws, "files": want})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/mirror/out", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = mirror.ReadTar(resp.Body, e.Local)
	return err
}

// mirrorTimeout bounds one copy each way.
const mirrorTimeout = 5 * time.Minute
