package daemon

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/atakang7/axon/v2/acp"
	"github.com/atakang7/axon/v2/acp/home"
	"github.com/atakang7/axon/v2/acp/piece"
	"github.com/atakang7/axon/v2/internal/records"
)

// handleWindow starts an agent in a process of its own for a window on this
// machine and carries their talk. The window may leave at any time: the agent
// finishes what it was asked, and another window finds it there.
func (d *Daemon) handleWindow(w http.ResponseWriter, r *http.Request) {
	if !owner(caller(r.Context())) {
		http.Error(w, "only this machine's own windows open agents here", http.StatusForbidden)
		return
	}
	var ask home.LineAsk
	if err := json.NewDecoder(r.Body).Decode(&ask); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if ask.PID > 0 {
		joinAgent(w, r, ask.PID)
		return
	}
	bin, args, err := agentProgram(ask)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	open := false
	err = acp.Carry(ask.Dir, bin, args, windowEnv(ask.Env), func() (io.ReadWriteCloser, error) {
		rw, err := takeLine(w)
		open = rw != nil
		return rw, err
	})
	switch {
	case err != nil && !open:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	case err != nil:
		log.Printf("axon env: an agent in %s ended: %v", ask.Dir, err)
	}
}

// agentProgram is how to start the agent a window asks for.
func agentProgram(ask home.LineAsk) (bin string, args []string, err error) {
	if ask.Agent == "" {
		bin, args, err = piece.Program(piece.Coder)
		return bin, append(append(args, "-acp"), ask.Args...), err
	}
	name := ask.Agent + "-agent"
	if !slices.Contains(piece.All, name) {
		return "", nil, fmt.Errorf("there is no agent %q", ask.Agent)
	}
	bin, args, err = piece.Program(name)
	return bin, append(args, ask.Args...), err
}

// takeLine makes the request the window's line to its agent.
func takeLine(w http.ResponseWriter) (io.ReadWriteCloser, error) {
	conn, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return nil, err
	}
	_, err = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+home.LineProtocol+"\r\n\r\n")
	return struct {
		io.Reader
		io.Writer
		io.Closer
	}{buf, conn, conn}, err
}

// joinAgent connects the window to an agent that already runs.
func joinAgent(w http.ResponseWriter, r *http.Request, pid int) {
	path, err := acp.DoorPath(pid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	agent, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(r.Context(), "unix", path)
	if err != nil {
		http.Error(w, "that agent does not run any more", http.StatusGone)
		return
	}
	defer agent.Close()
	window, err := takeLine(w)
	if window == nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer window.Close()
	if err != nil {
		return
	}
	go func() {
		_, _ = io.Copy(agent, window)
		_ = agent.Close()
	}()
	_, _ = io.Copy(window, agent)
}

// windowEnv is the window's environment, except for where the daemon is: the
// agent asks the one that started it.
func windowEnv(env []string) []string {
	var out []string
	ours := []string{"AXON_ENV_LISTEN", "AXON_ENV_NAME", "AXON_KEY_DIR", home.RulesEnv, records.RoadEnv}
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if name == "AXON_ENV_CHILD" || slices.Contains(ours, name) {
			continue
		}
		out = append(out, kv)
	}
	for _, name := range ours {
		if v := os.Getenv(name); v != "" {
			out = append(out, name+"="+v)
		}
	}
	return out
}
