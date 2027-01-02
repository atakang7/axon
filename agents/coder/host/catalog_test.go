package host

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/atakang7/axon/agents/coder/browser"
	"github.com/atakang7/axon/agents/coder/host/hosttest"
	axon "github.com/atakang7/axon/runtime"
)

func TestCheapestEndpointAccountsForCacheHits(t *testing.T) {
	eps := []modelEndpoint{
		// Cheapest list price, but no prompt cache.
		{Tag: "nocache", Prompt: 1e-6, Completion: 4e-6, Tools: true, Context: 200000, Uptime: 100},
		// Pricier input, cheap cache reads.
		{Tag: "cached", Prompt: 1.2e-6, Completion: 4e-6, CacheRead: 0.1e-6, Caching: true, Tools: true, Context: 200000, Uptime: 100},
		// Cheapest of all, but cannot call tools.
		{Tag: "notools", Prompt: 0.1e-6, Completion: 0.1e-6, Tools: false, Context: 200000, Uptime: 100},
		// Too small a context for the agent's budget.
		{Tag: "small", Prompt: 0.2e-6, Completion: 0.2e-6, Tools: true, Context: 32000, Uptime: 100},
		// Down.
		{Tag: "flaky", Prompt: 0.3e-6, Completion: 0.3e-6, Tools: true, Context: 200000, Uptime: 40},
	}
	heavyCache := usageProfile{Input: 30000, Output: 1000, HitRate: 0.8}
	if i := RankEndpoints(eps, heavyCache); eps[i].Tag != "cached" {
		t.Fatalf("picked %s; with an 80%% hit rate the caching endpoint is cheaper", eps[i].Tag)
	}
	want := 30000*(0.2*1.2e-6+0.8*0.1e-6) + 1000*4e-6
	if got := eps[1].CostPerReq; math.Abs(got-want) > 1e-12 {
		t.Fatalf("cost %g, want %g", got, want)
	}
	noCache := usageProfile{Input: 30000, Output: 1000, HitRate: 0}
	if i := RankEndpoints(eps, noCache); eps[i].Tag != "nocache" {
		t.Fatalf("picked %s; without cache hits the lower list price wins", eps[i].Tag)
	}
	for _, e := range eps[2:] {
		if e.Eligible {
			t.Fatalf("%s should be ineligible", e.Tag)
		}
	}
}

func TestProfileComesFromTheSessionsAccounting(t *testing.T) {
	if p := ProfileOf(nil); p.Input == 0 || p.HitRate == 0 {
		t.Fatalf("no default profile: %+v", p)
	}
	s := &axon.Session{PromptTokens: 100000, CompletionTokens: 4000, CachedTokens: 75000, Requests: 4}
	p := ProfileOf(s)
	if p.Input != 25000 || p.Output != 1000 || p.HitRate != 0.75 {
		t.Fatalf("profile %+v", p)
	}
}

func TestFavoritesAndSearch(t *testing.T) {
	var p ModelPrefs
	p.SetFavorite("z-ai/glm-5.2", true)
	p.SetFavorite("a/b", true)
	p.SetFavorite("z-ai/glm-5.2", false)
	p.SetFavorite("a/b", true)
	if len(p.Favorites) != 1 || p.Favorites[0] != "a/b" {
		t.Fatalf("favorites %v", p.Favorites)
	}
	models := []CatalogModel{{ID: "x/coder", Name: "X Coder", Tools: true}, {ID: "a/b", Name: "Zed B", Tools: true}, {ID: "x/chat", Name: "X Chat", Tools: false}}
	got := SearchCatalog(models, "", p.Favorites, 10)
	if len(got) != 2 || got[0].ID != "a/b" {
		t.Fatalf("favourites should lead and tool-less models be hidden: %v", got)
	}
	if got := SearchCatalog(models, "x cod", nil, 10); len(got) != 1 || got[0].ID != "x/coder" {
		t.Fatalf("search %v", got)
	}
}

func TestFreeModelsAreListedAndFilterable(t *testing.T) {
	var models []CatalogModel
	for i := 0; i < 80; i++ { // enough paid models to push free ones past any small cap
		models = append(models, CatalogModel{ID: fmt.Sprintf("a/paid-%02d", i), Name: fmt.Sprintf("A Paid %02d", i), Tools: true, Prompt: 1e-6, Completion: 2e-6})
	}
	models = append(models, CatalogModel{ID: "z/coder:free", Name: "Z Coder (free)", Tools: true},
		CatalogModel{ID: "z/notes:free", Name: "Z Notes (free)", Tools: false})
	all := SearchCatalog(models, "", nil, 1000)
	if len(all) != 81 || all[len(all)-1].ID != "z/coder:free" {
		t.Fatalf("free tool model missing from the full list: %d", len(all))
	}
	free := SearchCatalog(models, "", nil, 1000, true)
	if len(free) != 1 || free[0].ID != "z/coder:free" {
		t.Fatalf("free filter %v", free)
	}
	if f := FreeModels(models); len(f) != 2 {
		t.Fatalf("pruner list should include tool-less free models: %v", f)
	}
}

func TestRouterModelsWithVariablePricingAreNeverFree(t *testing.T) {
	router := CatalogModel{ID: "typesafe/jev-router", Name: "Jev Router", Tools: true, Variable: rawPricing{Prompt: "-1", Completion: "-1"}.variable()}
	free := CatalogModel{ID: "openrouter/free", Name: "Free Router", Tools: true}
	exact := CatalogModel{ID: "z/coder:free", Name: "Z Coder", Tools: true}
	models := []CatalogModel{router, free, exact}
	if IsFree(router) {
		t.Fatal("a variable-priced router bills the model it routes to")
	}
	got := SearchCatalog(models, "", nil, 1000, true)
	if len(got) != 2 || got[0].ID == router.ID || got[1].ID == router.ID {
		t.Fatalf("free filter %v", got)
	}
	if f := FreeModels(models); len(f) != 2 {
		t.Fatalf("pruner list must not offer the router: %v", f)
	}
	eps := []modelEndpoint{{Tag: "unknown", Variable: true, Tools: true, Context: 200000, Uptime: 100},
		{Tag: "priced", Prompt: 1e-6, Completion: 2e-6, Tools: true, Context: 200000, Uptime: 100}}
	if i := RankEndpoints(eps, usageProfile{Input: 1000, Output: 100}); eps[i].Tag != "priced" {
		t.Fatalf("auto route picked %s; unknown pricing must not rank as zero", eps[i].Tag)
	}
}

func TestVisionCapabilityDetection(t *testing.T) {
	if !(rawArchitecture{InputModalities: []string{"text", "image"}}).vision() {
		t.Fatal("input_modalities with image must report vision")
	}
	if !(rawArchitecture{Modality: "text+image->text"}).vision() {
		t.Fatal("text+image->text modality must report vision")
	}
	if (rawArchitecture{InputModalities: []string{"text"}, Modality: "text->text"}).vision() {
		t.Fatal("text-only architecture must not report vision")
	}
}

func TestMentorAndBrowserDiscoveryEdges(t *testing.T) {
	e := hosttest.New(t)
	e.InstallFakeBrowser(t)
	for v, want := range map[string]bool{"on": true, "0": false} {
		t.Setenv("AXON_MENTOR", v)
		if got := MentorEnabled(ModelPrefs{}); got != want {
			t.Errorf("AXON_MENTOR=%s: %v", v, got)
		}
	}
	// Chrome without node.
	pf := filepath.Join(e.Root, "pf")
	e.WriteFile(t, filepath.Join(pf, "Google", "Chrome", "Application", "chrome.exe"), "")
	t.Setenv("ProgramFiles", pf)
	t.Setenv("PATH", filepath.Join(e.Root, "empty"))
	if browser.DiscoverServer() != nil || browser.DiscoverMentorServer("") != nil {
		t.Error("no node means no bridge")
	}
	t.Setenv("ProgramFiles", "")
	t.Setenv("ProgramFiles(x86)", "")
	t.Setenv("LOCALAPPDATA", "")
	if browser.FindChromeFor("windows") != "" {
		t.Error("no install dirs means no Chrome")
	}
	mac := filepath.Join(e.Root, "Chrome")
	_ = os.WriteFile(mac, nil, 0o755)
	old := browser.MacChromePath
	browser.MacChromePath = mac
	defer func() { browser.MacChromePath = old }()
	if browser.FindChromeFor("darwin") != mac {
		t.Error("mac Chrome not found")
	}
	many := []CatalogModel{{ID: "a", Name: "a", Tools: true}, {ID: "b", Name: "b", Tools: true}}
	if got := SearchCatalog(many, "", nil, 1); len(got) != 1 {
		t.Errorf("limit = %d", len(got))
	}
	if len(browser.NewAgentTag()) != 6 {
		t.Error("agent tag")
	}
}

func TestCatalogLeftovers(t *testing.T) {
	e := hosttest.New(t)
	hosttest.Catalog(t, &OpenRouterAPI)
	ctx := context.Background()

	// A fresh cache is served without a fetch; a stale one when the fetch fails.
	cache := filepath.Join(e.UserDir, "catalog-v3.json")
	write := func(at time.Time) {
		b, _ := json.Marshal(map[string]any{"fetched": at, "models": []CatalogModel{{ID: "cached/m"}}})
		e.WriteFile(t, cache, string(b))
	}
	write(time.Now())
	if ms, err := LoadCatalog(ctx); err != nil || len(ms) != 1 || ms[0].ID != "cached/m" {
		t.Errorf("fresh cache = %v, %v", ms, err)
	}
	write(time.Now().Add(-1000 * time.Hour))
	old := OpenRouterAPI
	OpenRouterAPI = "http://127.0.0.1:1"
	if ms, err := LoadCatalog(ctx); err != nil || len(ms) != 1 {
		t.Errorf("stale cache on failure = %v, %v", ms, err)
	}
	OpenRouterAPI = old

	if ModelSupportsVision(axon.Settings{}, "fake", "") {
		t.Error("no model has no vision")
	}
	if err := getJSON(ctx, "://bad", time.Second, nil); err == nil {
		t.Error("bad url must fail")
	}

	// Model prefs cannot be saved under a file.
	blocker := filepath.Join(e.Root, "blocker")
	_ = os.WriteFile(blocker, nil, 0o644)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(blocker, "cfg"))
	t.Setenv("AXON_HOME", filepath.Join(blocker, "cfg"))
	if err := SaveModelPrefs(ModelPrefs{}); err == nil {
		t.Error("save under a file must fail")
	}
}
