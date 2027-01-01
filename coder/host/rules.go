package host

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/key"
	"github.com/atakang7/axon/v2/daemon/client"
	"github.com/atakang7/axon/v2/daemon/policy"
	"github.com/atakang7/axon/v2/daemon/trust"
	axon "github.com/atakang7/axon/v2/runtime"
)

var toolKinds = map[string]string{
	"bash": "execute", "bg": "execute", "env_exec": "execute",
	"read": "read", "read_file": "read", "view_image": "read",
	"edit": "edit", "write": "edit", "write_file": "edit",
	"grep": "search", "glob": "search", "web_search": "search", "web_fetch": "fetch",
}

// ToolKind is ACP's word for what the tool called name does.
func ToolKind(name string) string { return cmp.Or(toolKinds[name], "other") }

// daemonBack is how long a daemon that is being replaced may take to return.
const daemonBack = 30 * time.Second

// askTheDaemon has the daemon that started this agent look up every tool call
// in the machine's rules. It is nil for an agent run by hand.
func askTheDaemon(agent, wd string) func(context.Context, axon.ToolCall) error {
	if os.Getenv(client.RulesEnv) != "daemon" {
		return nil
	}
	road := sync.OnceValue(func() *http.Client { return client.As(key.Agent, agent).Client(0) })
	job := rand.Text()
	return func(ctx context.Context, tc axon.ToolCall) error {
		body, err := json.Marshal(policy.Call{Kind: ToolKind(tc.Function.Name), Title: tc.Function.Name, Input: json.RawMessage(tc.Function.Arguments), Cwd: wd})
		if err != nil {
			return err
		}
		var resp *http.Response
		for gaveUp := time.Now().Add(daemonBack); ; {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, trust.URL(home.Addr())+client.MayPath, bytes.NewReader(body))
			if err != nil {
				return err
			}
			req.Header.Set(client.JobHeader, job)
			if resp, err = road().Do(req); err == nil {
				break
			}
			if ctx.Err() != nil || time.Now().After(gaveUp) {
				return fmt.Errorf("the daemon that keeps this machine's rules does not answer, so nothing was done: %w", err)
			}
			time.Sleep(200 * time.Millisecond)
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNoContent {
			return nil
		}
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return errors.New(strings.TrimSpace(string(why)))
	}
}
