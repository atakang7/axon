package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/internal/cycle"
)

func execFleetCyclesHTTP(ctx context.Context, baseURL, action, cycleID string, spec cycle.Spec) (string, string) {
	base := strings.TrimRight(baseURL, "/")
	cli := &http.Client{Timeout: 8 * time.Second}
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "list":
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/cycles", nil)
		if err != nil {
			return errJSON(err), "list cycles failed"
		}
		resp, err := cli.Do(req)
		if err != nil {
			return errJSON(err), "list cycles failed: " + err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		return string(b), "listed cycles"
	case "start":
		raw, _ := json.Marshal(spec)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/cycles", bytes.NewReader(raw))
		if err != nil {
			return errJSON(err), "start cycle failed"
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := cli.Do(req)
		if err != nil {
			return errJSON(err), "start cycle failed: " + err.Error()
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
		if resp.StatusCode >= 300 {
			return errJSON(fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))), "start cycle FAILED"
		}
		return string(b), fmt.Sprintf("started cycle (%s -> %s)", spec.Builder.Runner, spec.Verifier.Runner)
	case "stop":
		if strings.TrimSpace(cycleID) == "" {
			cycleID = "all"
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, base+"/v1/cycles/"+url.PathEscape(cycleID), nil)
		if err != nil {
			return errJSON(err), "stop cycle failed"
		}
		resp, err := cli.Do(req)
		if err != nil {
			return errJSON(err), "stop cycle failed: " + err.Error()
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4*1024))
			return errJSON(fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))), "stop cycle FAILED"
		}
		return `{"ok":true}`, "stopped cycle " + cycleID
	default:
		return `{"error":"unknown fleet_cycles action"}`, "unknown fleet_cycles action"
	}
}
