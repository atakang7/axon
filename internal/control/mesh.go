package control

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/http/httputil"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// PeerNode describes one local or Tailscale-connected Axon node participating
// in the unified Control Center mesh.
type PeerNode struct {
	Name    string   `json:"name"`
	BaseURL string   `json:"base_url"` // e.g. "http://100.64.0.2:19336"
	OS      string   `json:"os,omitempty"`
	Folder  string   `json:"folder,omitempty"`
	Tools   []string `json:"tools,omitempty"`
	Token   string   `json:"-"`
	Local   bool     `json:"local"`
	Online  bool     `json:"online"`
	// Does is what it does for the user now, beside work, in plain words. It is
	// seen, not set: another machine may do it tomorrow.
	Does []string `json:"does,omitempty"`
}

// MeshOverview is the merged multi-machine snapshot returned by GET /v1/mesh/overview
// so Control Center (/board v2) renders zperson + lab + any peer in one glass.
type MeshOverview struct {
	Self          string       `json:"self"`
	FocusedCardID string       `json:"focused_card_id,omitempty"`
	Peers         []PeerNode   `json:"peers"`
	Agents        []AgentState `json:"agents"`
	Cards         []WorkCard   `json:"cards"`
}

// Peers returns discovered peer nodes (always including self).
func (m *Manager) Peers(ctx context.Context) []PeerNode {
	m.mu.RLock()
	fn := m.peersFn
	self := m.machine
	m.mu.RUnlock()
	if fn != nil {
		if list := fn(ctx); len(list) > 0 {
			return list
		}
	}
	return []PeerNode{{Name: self, Local: true, Online: true}}
}

// MeshOverview queries local state and fans out concurrently to all remote
// peers. One that is off is given up on quickly, one that is only busy is not.
func (m *Manager) MeshOverview(ctx context.Context, openCardsOnly bool) MeshOverview {
	localAgents, _ := m.List(ctx)
	localCards, _ := m.ListCards(ctx, openCardsOnly)
	peers := m.Peers(ctx)

	m.mu.RLock()
	focused := m.focusedCardID
	self, does := m.machine, m.doesFn
	m.mu.RUnlock()
	if does != nil {
		for i := range peers {
			peers[i].Does = does(peers[i].Name)
		}
	}

	var mu sync.Mutex
	allAgents := append([]AgentState(nil), localAgents...)
	allCards := append([]WorkCard(nil), localCards...)

	var wg sync.WaitGroup
	for i := range peers {
		if peers[i].Local {
			peers[i].Online = true
			continue
		}
		if strings.TrimSpace(peers[i].BaseURL) == "" {
			peers[i].Online = false
			continue
		}
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p := peers[idx]
			pctx, cancel := reached(ctx, 1500*time.Millisecond, 4*time.Second)
			defer cancel()
			cli := &HTTPClient{BaseURL: p.BaseURL, Token: p.Token}
			ag, aerr := cli.List(pctx)
			cd, cerr := cli.ListCards(pctx, openCardsOnly)
			mu.Lock()
			defer mu.Unlock()
			if aerr == nil || cerr == nil {
				peers[idx].Online = true
				for _, a := range ag { // machines that share their timers all list them
					if a.Kind != KindTimer || !slices.ContainsFunc(allAgents, func(b AgentState) bool { return a.ID == b.ID }) {
						allAgents = append(allAgents, a)
					}
				}
				allCards = append(allCards, cd...)
			}
		}(i)
	}
	wg.Wait()

	allCards = slices.DeleteFunc(allCards, func(c WorkCard) bool { return c.Status == CardRound })
	sort.Slice(allCards, func(i, j int) bool { return allCards[i].CreatedAt.After(allCards[j].CreatedAt) })
	if allCards == nil {
		allCards = []WorkCard{}
	}
	return MeshOverview{
		Self:          self,
		FocusedCardID: focused,
		Peers:         peers,
		Agents:        foldChecks(allAgents),
		Cards:         allCards,
	}
}

// reached ends after accept when no machine took the connection by then, and
// after answer in any case: a machine that is there may only be busy.
func reached(ctx context.Context, accept, answer time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, answer)
	nobody := time.AfterFunc(accept, cancel)
	return httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { nobody.Stop() },
	}), cancel
}

// foldChecks shows an agent that checks another's work as part of that one:
// nobody asked for it by name.
func foldChecks(all []AgentState) []AgentState {
	checking := map[string]AgentState{}
	shown := make([]AgentState, 0, len(all))
	for _, a := range all {
		if a.For == "" {
			shown = append(shown, a)
		} else if a.Status == StatusWorking {
			checking[a.For] = a
		}
	}
	for i, a := range shown {
		if by, ok := checking[a.ID]; ok && a.Status == StatusIdle {
			shown[i].Status, shown[i].CurrentStep = StatusWorking, fmt.Sprintf("being checked by %s, round %d", by.Runner, by.Turn)
		}
	}
	return shown
}

// ResolvePeerClient returns an HTTPClient targeting machine if it refers to a
// remote peer, or (nil, false) if machine is empty or local.
func (m *Manager) ResolvePeerClient(ctx context.Context, machine string) (*HTTPClient, bool) {
	target := strings.TrimSpace(machine)
	if target == "" || strings.EqualFold(target, m.machine) || strings.EqualFold(target, "local") {
		return nil, false
	}
	for _, p := range m.Peers(ctx) {
		if !p.Local && strings.EqualFold(p.Name, target) && p.BaseURL != "" {
			return &HTTPClient{BaseURL: p.BaseURL, Token: p.Token}, true
		}
	}
	return nil, false
}

// servePeerAPI passes /v1/peer/{machine}/{rest...} on to that machine's own
// /v1/{rest...}, so Control Center steers agents and answers cards anywhere
// from the one page it is on.
func (m *Manager) servePeerAPI(w http.ResponseWriter, r *http.Request) {
	machine := r.PathValue("machine")
	cli, ok := m.ResolvePeerClient(r.Context(), machine)
	if !ok {
		http.Error(w, fmt.Sprintf("unknown peer machine %q", machine), http.StatusNotFound)
		return
	}
	upstream, err := url.Parse(cli.BaseURL)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	rest := r.PathValue("rest")
	proxy := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		pr.Out.URL.Scheme, pr.Out.URL.Host = upstream.Scheme, upstream.Host
		pr.Out.URL.Path, pr.Out.URL.RawPath = "/v1/"+rest, ""
		pr.Out.Host = upstream.Host
		// This daemon already checked where the request came from.
		pr.Out.Header.Del("Origin")
		pr.Out.Header.Del("Authorization")
		if cli.Token != "" {
			pr.Out.Header.Set("Authorization", "Bearer "+cli.Token)
		}
	}, ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
		http.Error(w, machine+" cannot be reached right now", http.StatusBadGateway)
	}}
	proxy.ServeHTTP(w, r)
}

// ServeRemotePortProxy reverse-proxies /v1/proxy/{machine}/{port}/{rest...} to
// http://<peer-host>:<port>/{rest...} so clicking "Open Live" on a preview built
// on a remote Tailscale node (like `lab`) works from Desktop or Phone seamlessly.
func (m *Manager) ServeRemotePortProxy(w http.ResponseWriter, r *http.Request, machine, portStr, rest string) {
	port, err := strconv.Atoi(strings.TrimSpace(portStr))
	if err != nil || port <= 0 || port > 65535 {
		http.Error(w, "invalid port", http.StatusBadRequest)
		return
	}
	host := "localhost" // some dev servers listen on ::1 only
	if target := strings.TrimSpace(machine); target != "" && !strings.EqualFold(target, m.machine) && !strings.EqualFold(target, "local") {
		found := false
		for _, p := range m.Peers(r.Context()) {
			if strings.EqualFold(p.Name, target) && p.BaseURL != "" {
				if u, uerr := url.Parse(p.BaseURL); uerr == nil && u.Hostname() != "" {
					host = u.Hostname()
					found = true
					break
				}
			}
		}
		if !found {
			http.Error(w, fmt.Sprintf("unknown peer machine %q", machine), http.StatusNotFound)
			return
		}
	}
	upstream, err := url.Parse("http://" + net.JoinHostPort(host, strconv.Itoa(port)))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	proxy := &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) {
		pr.Out.URL.Scheme, pr.Out.URL.Host = upstream.Scheme, upstream.Host
		pr.Out.URL.Path, pr.Out.URL.RawPath = "/"+strings.TrimPrefix(rest, "/"), ""
		// Keep the page's own spelling of its path, such as an encoded slash.
		if parts := strings.SplitN(pr.In.URL.EscapedPath(), "/", 6); len(parts) == 6 {
			pr.Out.URL.RawPath = "/" + parts[5]
		}
		pr.Out.URL.RawQuery = pr.In.URL.RawQuery
		pr.Out.Host = upstream.Host
		// The token is for this daemon, not for whatever page is shown.
		pr.Out.Header.Del("Authorization")
	}}
	proxy.ServeHTTP(w, r)
}
