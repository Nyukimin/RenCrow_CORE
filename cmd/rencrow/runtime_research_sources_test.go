package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	coreresearch "github.com/Nyukimin/RenCrow_CORE/internal/application/research"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/toolloop"
	webgatherapp "github.com/Nyukimin/RenCrow_CORE/internal/application/webgather"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	"github.com/Nyukimin/RenCrow_CORE/modules/browseractor"
	"github.com/Nyukimin/RenCrow_CORE/modules/core"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/provider"
)

type wikiResearchTransport func(*http.Request) (*http.Response, error)

func (f wikiResearchTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGeneralResearchUsesPinnedWikiBodyOnlyAfterGoogle(t *testing.T) {
	const google = modulewebgather.GoogleBrowserSearchProvider
	const objective = "ゲーム『作品名』が最初に発売された機種を調べて。出典も教えて。"
	const canonical = "https://ja.wikipedia.org/wiki/Game"
	const pinned = "https://ja.wikipedia.org/w/index.php?oldid=99"
	for _, blocked := range []bool{false, true} {
		t.Run(map[bool]string{false: "google_body", true: "secondary_body"}[blocked], func(t *testing.T) {
			cfg := &config.Config{Research: config.ResearchConfig{
				Enabled: true, ArtifactRoot: t.TempDir(), MediaWikiSite: "ja",
				PermittedProviders:            []string{google, provider.MediaWikiID},
				ProviderRetentionAllowedHosts: map[string][]string{google: {"example.org"}, provider.MediaWikiID: {"ja.wikipedia.org"}},
			}}
			browser := &researchBrowserSearchFixture{empty: blocked}
			search := webgatherapp.NewSearchUseCase(nil, map[string]modulewebgather.SearchProvider{google: webgather.NewGoogleBrowserSearchProvider(browser)})
			l1, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = l1.Close() })
			e, store, err := buildResearchEngine(cfg, search, researchTestFetcher{}, l1)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			var wikiCalls int
			wiki, err := provider.NewMediaWiki("ja", provider.Policy{Retain: true}, wikiResearchTransport(func(r *http.Request) (*http.Response, error) {
				wikiCalls++
				q := r.URL.Query()
				var body string
				switch {
				case q.Get("gsrsearch") == "ゲーム prefix:作品名":
					body = `{"query":{"pages":[{"pageid":6,"index":1,"title":"作品名の関連作品","fullurl":"https://ja.wikipedia.org/wiki/Related","lastrevid":98},{"pageid":7,"index":2,"title":"作品名 (ゲーム)","fullurl":"` + canonical + `","lastrevid":99}]}}`
				case q.Get("oldid") == "99":
					body = `{"parse":{"pageid":7,"title":"Game","revid":99,"text":"<p>Published for Example Console.</p>"}}`
				default:
					t.Fatalf("unexpected MediaWiki request: %v", q)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			}))
			if err != nil {
				t.Fatal(err)
			}
			routes := e.Ports.Discovery.(*researchSources)
			routes.sources[provider.MediaWikiID] = wiki
			for _, objective := range []string{"作品を公式サイトの資料で調べて。出典も教えて。", "資料は一次情報だけで調べて。出典も教えて。"} {
				if routes.discoveryEligible(engine.DiscoveryRequest{Request: c.Request{Objective: objective, SourceKinds: []string{"web"}}, Provider: c.Capability{ProviderID: provider.MediaWikiID}}) {
					t.Fatalf("secondary source allowed for %q", objective)
				}
			}
			env := c.Envelope{TaskID: string(core.NewTaskID()), RunID: string(core.NewRunID()), TraceID: string(core.NewTraceID()), RequestID: string(core.NewRequestID()), Actor: "mio", DataScope: "user", OwnerID: "user:test", PolicyRevision: e.PolicyRevision}
			request := c.Request{SchemaVersion: c.RequestSchema, Objective: objective, Query: "作品名 発売 機種", Mode: "collect", SourceKinds: []string{"web"}}
			request.Outputs.Report = c.ReportRequirement{Required: true, Format: "markdown"}
			result, err := e.Run(context.Background(), env, request)
			if err != nil || result.Status != "succeeded" || len(result.SearchPath) == 0 || result.SearchPath[0].ProviderID != google || result.VerifiedEvidence == nil || result.VerifiedEvidence.Documents != 1 || result.Counts.RecordsSaved != 1 || len(result.Receipts) != 1 {
				t.Fatalf("unexpected search outcome = %+v, %v", result, err)
			}
			if _, err := e.Ports.Owner.Verify(context.Background(), env, result.Receipts[0]); err != nil {
				t.Fatal(err)
			}
			if blocked {
				if wikiCalls != 2 || len(result.SearchPath) != 2 || result.SearchPath[1].ProviderID != provider.MediaWikiID || !strings.Contains(result.Report, pinned) || result.Candidates[0].URL != canonical {
					t.Fatalf("pinned secondary source missing: calls=%d result=%+v", wikiCalls, result)
				}
			} else if wikiCalls != 0 || len(result.SearchPath) != 1 || !strings.Contains(result.Report, "https://example.org/evidence") {
				t.Fatalf("Google body acquisition should suffice: calls=%d result=%+v", wikiCalls, result)
			}
		})
	}
}

type researchSourceSpy struct {
	searched, acquired int
	document           c.Document
}

func (s *researchSourceSpy) Discover(context.Context, engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
	s.searched++
	return engine.DiscoveryResult{}, nil
}
func (s *researchSourceSpy) Acquire(context.Context, c.Candidate) (engine.AcquireResult, error) {
	s.acquired++
	return engine.AcquireResult{Document: s.document}, nil
}

func TestResearchSourceRoutesRemainSeparateFromWebAndExplicitlyConfigured(t *testing.T) {
	web, wiki := &researchSourceSpy{}, &researchSourceSpy{}
	routes := &researchSources{web: web, sources: map[string]researchSourcePort{"mediawiki": wiki}, policy: func(context.Context, c.Candidate) (bool, bool) { return true, true }}
	_, _ = routes.Discover(context.Background(), engine.DiscoveryRequest{Provider: c.Capability{ProviderID: "mediawiki"}})
	_, _ = routes.Acquire(context.Background(), c.Candidate{ProviderID: "mediawiki"})
	_, _ = routes.Acquire(context.Background(), c.Candidate{ProviderID: "direct"})
	blocked, err := routes.Acquire(context.Background(), c.Candidate{ProviderID: "pypi"})
	if wiki.searched != 1 || wiki.acquired != 1 || web.acquired != 1 || err == nil || blocked.Code != "unavailable" {
		t.Fatalf("source route fallback: web=%+v wiki=%+v blocked=%+v err=%v", web, wiki, blocked, err)
	}
	for _, cfg := range []config.ResearchConfig{
		{PermittedProviders: []string{"mediawiki"}},
		{PermittedProviders: []string{"pypi"}},
		{PermittedProviders: []string{"unknown"}},
		{PermittedProviders: []string{"rss_atom", "rss_atom"}},
	} {
		if _, _, err := configureResearchSources(cfg, coreresearch.NewAdapters(nil, nil, nil), false, nil); err == nil {
			t.Fatalf("unverified configuration accepted: %+v", cfg)
		}
	}
	r, caps, err := configureResearchSources(config.ResearchConfig{PermittedProviders: []string{"rss_atom", "mediawiki", "pypi"}, MediaWikiSite: "ja", PyPIAllowedLicenses: []string{"MIT"}}, coreresearch.NewAdapters(nil, nil, nil), false, nil)
	if err != nil || len(caps) != 3 || len(r.sources) != 2 || caps[1].SourceKinds[0] != "mediawiki" || caps[2].SourceKinds[0] != "pypi" {
		t.Fatalf("source configuration lost typed capability: %+v %v", caps, err)
	}
}

func TestResearchDirectCapabilityTracksConfiguredFetcherWithoutAddingSearch(t *testing.T) {
	_, fixture, _ := researchOwnerFixture(t)
	web := fixture.Ports.Acquisition.(*coreresearch.Adapters)
	routes, caps, err := configureResearchSources(config.ResearchConfig{}, web, true, func(context.Context, c.Candidate) (bool, bool) { return true, true })
	if err != nil || len(caps) != 1 || caps[0].ProviderID != "direct" || len(caps[0].SourceKinds) != 1 || caps[0].SourceKinds[0] != "web" || caps[0].Search || !caps[0].FetchText || !caps[0].Enabled || !caps[0].Ready || !caps[0].FreeAllowed {
		t.Fatalf("configured direct acquisition capability is incorrect: caps=%+v err=%v", caps, err)
	}
	acquired, err := routes.Acquire(context.Background(), c.Candidate{ProviderID: "direct", SourceKind: "web", URL: "https://example.org/registered"})
	if err != nil || acquired.Document.FinalURL != "https://example.org/registered" {
		t.Fatalf("registered direct source did not use the configured web acquisition route: acquired=%+v err=%v", acquired, err)
	}
	_, unconfiguredCaps, err := configureResearchSources(config.ResearchConfig{}, coreresearch.NewAdapters(nil, nil, nil), false, nil)
	if err != nil || len(unconfiguredCaps) != 0 {
		t.Fatalf("nil fetcher was reported as a ready direct route: caps=%+v err=%v", unconfiguredCaps, err)
	}
}

func TestResearchTechnicalSourcesRequireExplicitPoliciesAndNeverFallBackToWeb(t *testing.T) {
	ids := []string{provider.GitHubID, provider.HuggingFaceID, provider.ArxivID}
	licenses := map[string][]string{
		provider.GitHubID: {"MIT"}, provider.HuggingFaceID: {"apache-2.0", "cc-by-4.0"}, provider.ArxivID: {"CC0-1.0"},
	}
	for _, id := range ids {
		if _, _, err := configureResearchSources(config.ResearchConfig{PermittedProviders: []string{id}}, nil, false, nil); err == nil {
			t.Fatalf("technical source %q accepted without a retention policy", id)
		}
	}
	for _, policy := range []map[string][]string{{"unknown": {"MIT"}}, {provider.GitHubID: {" MIT"}}} {
		if _, _, err := configureResearchSources(config.ResearchConfig{ProviderAllowedLicenses: policy}, nil, false, nil); err == nil {
			t.Fatalf("noncanonical provider retention policy accepted: %+v", policy)
		}
	}
	routes, caps, err := configureResearchSources(config.ResearchConfig{PermittedProviders: ids, ProviderAllowedLicenses: licenses}, nil, false, nil)
	if err != nil || len(caps) != len(ids) || len(routes.sources) != len(ids) {
		t.Fatalf("technical source composition is unavailable: caps=%+v err=%v", caps, err)
	}
	wantKinds := []string{"github", "huggingface", "arxiv"}
	for i, cap := range caps {
		if cap.ProviderID != ids[i] || len(cap.SourceKinds) != 1 || cap.SourceKinds[0] != wantKinds[i] || !cap.Search || !cap.FetchText || !cap.FreeAllowed {
			t.Fatalf("technical source contract mismatch: %+v", cap)
		}
	}
	web := &researchSourceSpy{}
	disabled := &researchSources{web: web, sources: map[string]researchSourcePort{}}
	for _, id := range ids {
		got, err := disabled.Acquire(context.Background(), c.Candidate{ProviderID: id})
		if err == nil || got.Code != "unavailable" || web.acquired != 0 {
			t.Fatalf("disabled %q fell back to generic web: result=%+v calls=%d err=%v", id, got, web.acquired, err)
		}
	}
}

func TestResearchSourcePolicyDeniesTextBeforeEngineRetention(t *testing.T) {
	for _, finalURL := range []string{"https://example.org/allowed", "https://elsewhere.example/document"} {
		source := &researchSourceSpy{document: c.Document{OriginalURL: "https://example.org/allowed", FinalURL: finalURL, Text: "retained source text", RetentionAllowed: true}}
		routes := &researchSources{sources: map[string]researchSourcePort{"mediawiki": source}, policy: func(_ context.Context, candidate c.Candidate) (bool, bool) {
			return candidate.URL == "https://example.org/allowed", false
		}}
		blocked, err := routes.Acquire(context.Background(), c.Candidate{ProviderID: "mediawiki", URL: "https://forbidden.example/source"})
		if err != nil || blocked.Code != "blocked_by_policy" || blocked.Document.Text != "" || source.acquired != 0 {
			t.Fatalf("denied original source reached acquisition/retention: result=%+v err=%v", blocked, err)
		}
		got, err := routes.Acquire(context.Background(), c.Candidate{ProviderID: "mediawiki", URL: "https://example.org/allowed"})
		if err != nil || source.acquired != 1 {
			t.Fatalf("allowed source acquisition failed: %+v %v", got, err)
		}
		if finalURL != "https://example.org/allowed" && (got.Code != "blocked_by_policy" || got.Document.Text != "") {
			t.Fatalf("denied final source text escaped into Engine: %+v", got)
		}
	}
}

func TestResearchDirectSourcePolicyDeniesAcquisitionBeforeFetch(t *testing.T) {
	web := &researchSourceSpy{}
	routes := &researchSources{web: web, policy: func(context.Context, c.Candidate) (bool, bool) { return false, false }}
	result, err := routes.Acquire(context.Background(), c.Candidate{ProviderID: "direct", URL: "https://forbidden.example/source"})
	if err != nil || result.Code != "blocked_by_policy" || web.acquired != 0 {
		t.Fatalf("unapproved direct source reached fetch: result=%+v calls=%d err=%v", result, web.acquired, err)
	}
}

func TestResearchProviderRetentionDoesNotAuthorizeDirectFetching(t *testing.T) {
	policy := configuredResearchSourcePolicy(config.ResearchConfig{
		RetentionAllowedHosts:         []string{"www.rfc-editor.org"},
		ProviderRetentionAllowedHosts: map[string][]string{provider.GitHubID: {"github.com"}},
	})
	for _, fixture := range []struct {
		provider, url string
		retained      bool
	}{
		{provider.GitHubID, "https://github.com/owner/repo", true},
		{"direct", "https://github.com/owner/repo", false},
		{"direct", "https://www.rfc-editor.org/rfc/rfc1149.txt", true},
		{provider.GitHubID, "https://github.com.evil.example/owner/repo", false},
		{provider.GitHubID, "https://user@github.com/owner/repo", false},
	} {
		retained, _ := policy(context.Background(), c.Candidate{ProviderID: fixture.provider, URL: fixture.url})
		if retained != fixture.retained {
			t.Fatalf("provider-scoped retention leaked into another route: %+v retained=%v", fixture, retained)
		}
	}
}

type researchSearchProviderFunc func(context.Context, modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error)

func (f researchSearchProviderFunc) Search(ctx context.Context, req modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
	return f(ctx, req)
}

type researchBrowserSearchFixture struct {
	searches []string
	empty    bool
	limited  bool
}

func (f *researchBrowserSearchFixture) Run(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
	page, err := url.Parse(req.StartURL)
	if err != nil {
		return browseractor.RunResponse{}, err
	}
	f.searches = append(f.searches, page.Query().Get("q"))
	if f.limited {
		return browseractor.RunResponse{FinalURL: req.StartURL, DocumentHTTPStatus: http.StatusTooManyRequests}, nil
	}
	var links []browseractor.CaptureLink
	if !f.empty {
		links = []browseractor.CaptureLink{{URL: "https://example.org/evidence", Title: "Source"}}
	}
	return browseractor.RunResponse{
		Status: browseractor.StatusCompleted, FinalURL: req.StartURL,
		Actions: []browseractor.ActionResult{{
			Type: "capture", Status: browseractor.StatusCompleted,
			Capture: &browseractor.Capture{Kind: "links", SourceURL: req.StartURL, Links: links},
		}},
	}, nil
}

func TestResearchGoogleRestRoutesAndPersistsSearXNGDiscovery(t *testing.T) {
	const google = modulewebgather.GoogleBrowserSearchProvider
	const source = "https://example.org/fallback"
	ctx := context.Background()
	calls := 0
	searxng := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/search" || r.URL.Query().Get("format") != "json" || r.URL.Query().Get("q") == "" {
			t.Errorf("unexpected SearXNG request: %s", r.URL)
		}
		_, _ = io.WriteString(w, `{"results":[{"url":"`+source+`","title":"Fallback","content":"Discovery only","engine":"mojeek"}]}`)
	}))
	t.Cleanup(searxng.Close)
	cfg := &config.Config{Research: config.ResearchConfig{
		Enabled: true, ArtifactRoot: t.TempDir(), MediaWikiSite: "ja",
		PermittedProviders: []string{google, "searxng", provider.MediaWikiID},
	}, WebGather: config.WebGatherConfig{SearXNGBaseURL: searxng.URL}}
	browser := &researchBrowserSearchFixture{}
	makeSearch := func() *webgatherapp.SearchUseCase {
		scoped := webgatherapp.NewResearchScopedSearchCache(webgather.NewGoogleIndexCache(cfg.Research.ArtifactRoot, 7*24*time.Hour), func(ctx context.Context) (webgatherapp.ResearchCacheScope, bool) {
			env, ok := engine.ExecutionEnvelope(ctx)
			return webgatherapp.ResearchCacheScope{DataScope: env.DataScope, OwnerID: env.OwnerID}, ok
		})
		return webgatherapp.NewSearchUseCase(nil, map[string]modulewebgather.SearchProvider{
			google:    webgather.NewGoogleBrowserSearchProvider(browser).WithPersistentCooldown(cfg.Research.ArtifactRoot),
			"searxng": webgather.NewSearXNGProvider(cfg.WebGather.SearXNGBaseURL),
		}).WithGoogleIndexCache(scoped)
	}
	e, store, err := buildResearchEngine(cfg, makeSearch(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	wiki := &researchSourceSpy{}
	e.Ports.Discovery.(*researchSources).sources[provider.MediaWikiID] = wiki
	run := func(query string, kinds ...string) c.Result {
		t.Helper()
		env := c.Envelope{
			TaskID: string(core.NewTaskID()), RunID: string(core.NewRunID()), TraceID: string(core.NewTraceID()),
			RequestID: string(core.NewRequestID()), Actor: "mio", DataScope: "user", OwnerID: "user:test", PolicyRevision: e.PolicyRevision,
		}
		request := c.Request{SchemaVersion: c.RequestSchema, Objective: query, Query: query, Mode: "search_only", SourceKinds: kinds}
		result, err := e.Run(ctx, env, request)
		if err != nil || len(result.SearchPath) == 0 {
			t.Fatalf("run %q = %+v, %v", query, result, err)
		}
		record, err := store.Load(ctx, result.RunID)
		if err != nil || len(record.Result.SearchPath) != len(result.SearchPath) {
			t.Fatalf("stored run = %+v, %v", record, err)
		}
		return record.Result
	}
	first := run("cached query", "web", provider.MediaWikiID)
	if first.SearchPath[0].ProviderID != google || first.SearchPath[0].Browser.CacheHit || wiki.searched != 1 {
		t.Fatalf("active result = %+v, wiki calls=%d", first.SearchPath, wiki.searched)
	}
	browser.limited = true
	switched := run("new query", "web", provider.MediaWikiID)
	attempt := switched.SearchPath[0]
	if attempt.ProviderID != "searxng" || attempt.RequestedProviderID != google || attempt.FallbackReason != "google_resting" ||
		attempt.Browser.HTTPStatus != http.StatusTooManyRequests || attempt.Browser.RestObservedAt == nil ||
		len(switched.Candidates) != 1 || switched.Candidates[0].ProviderID != "searxng" || switched.Candidates[0].URL != source || wiki.searched != 2 {
		t.Fatalf("switched result = %+v, wiki calls=%d", switched, wiki.searched)
	}
	// Replace the search and cache instances, as on process restart.
	e.Ports.Discovery.(*researchSources).web = coreresearch.NewAdapters(makeSearch(), nil, nil)
	cached := run("cached   query", "web")
	if !cached.SearchPath[0].Browser.CacheHit || cached.SearchPath[0].ProviderID != google || len(browser.searches) != 2 || calls != 1 {
		t.Fatalf("cached result = %+v, Google calls=%v SearXNG calls=%d", cached, browser.searches, calls)
	}
	searxng.Close()
	degraded := run("another query", "web", provider.MediaWikiID)
	if degraded.SearchPath[0].Code != "searxng_unavailable" || degraded.SearchPath[1].ProviderID != provider.MediaWikiID ||
		degraded.Status == "running" || wiki.searched != 3 || len(browser.searches) != 2 {
		t.Fatalf("degraded result = %+v, wiki calls=%d Google calls=%v", degraded, wiki.searched, browser.searches)
	}
}

func TestResearchUsesConfiguredGoogleBrowserForOrdinarySearch(t *testing.T) {
	ctx := context.Background()
	const google = modulewebgather.GoogleBrowserSearchProvider
	cfg := &config.Config{Research: config.ResearchConfig{
		Enabled: true, ArtifactRoot: t.TempDir(), PermittedProviders: []string{google, "bing_rss"},
		ProviderRetentionAllowedHosts: map[string][]string{google: {"example.org"}},
	}}
	if _, err := configureResearchSearchProviders(cfg, nil); err == nil {
		t.Fatal("Google was configured without Browser Actor permission")
	}
	disabled := false
	cfg.Research.GoogleRestOn429 = &disabled
	if providers, err := configureResearchSearchProviders(cfg, nil); err != nil || providers[google] != nil {
		t.Fatalf("disabled Google was wired: %v, %v", providers, err)
	}
	_, caps, err := configureResearchSources(cfg.Research, coreresearch.NewAdapters(nil, nil, nil), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, capability := range caps {
		if capability.ProviderID == google {
			t.Fatal("disabled Google is still a discovery capability")
		}
	}
	cfg.Research.GoogleRestOn429 = nil
	cfg.BrowserActor.Enabled = true
	cfg.BrowserActor.AllowedOrigins = []string{webgather.GoogleBrowserSearchOrigin}
	var alternateSearches []modulewebgather.SearchRequest
	workerProviders := map[string]modulewebgather.SearchProvider{
		"bing_rss": researchSearchProviderFunc(func(_ context.Context, req modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
			alternateSearches = append(alternateSearches, req)
			return modulewebgather.SearchResponse{Results: []modulewebgather.SearchResult{{URL: "https://example.org/alternate", Title: "Alternate"}}}, nil
		}),
	}
	providers, err := configureResearchSearchProviders(cfg, workerProviders)
	if err != nil || providers[google] == nil || len(workerProviders) != 1 || workerProviders[google] != nil {
		t.Fatalf("Research provider configuration = %v, %v", providers, err)
	}
	browser := &researchBrowserSearchFixture{}
	providers[google] = webgather.NewGoogleBrowserSearchProvider(browser)
	searcher := webgatherapp.NewSearchUseCase(nil, providers)
	e, store, err := buildResearchEngine(cfg, searcher, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	for _, query := range []string{"映画 ゴジラ", "作家 夏目漱石", "書籍 吾輩は猫である"} {
		browser.empty = strings.HasPrefix(query, "書籍")
		request, err := toolloop.NormalizeResearchRequest(query+"を検索だけお願いします", query)
		if err != nil || request.Provider != "" {
			t.Fatalf("normal research request = %+v, %v", request, err)
		}
		env := c.Envelope{
			TaskID: string(core.NewTaskID()), RunID: string(core.NewRunID()), TraceID: string(core.NewTraceID()),
			RequestID: string(core.NewRequestID()), Actor: "mio", DataScope: "user", OwnerID: "user:test", PolicyRevision: e.PolicyRevision,
		}
		result, err := e.Run(ctx, env, request)
		if err != nil || result.Counts.SearchCalls != 1 || len(result.SearchPath) != 1 ||
			result.SearchPath[0].ProviderID != google || browser.searches[len(browser.searches)-1] != query {
			t.Fatalf("Research result for %q = %+v, %v", query, result, err)
		}
		if browser.empty {
			if len(result.Candidates) != 0 || len(alternateSearches) != 0 {
				t.Fatalf("ordinary discovery used a legacy fallback: %+v", result)
			}
			continue
		}
		if result.Status != "succeeded" || result.SearchTermination != "candidates_found" || len(result.Candidates) != 1 ||
			result.Candidates[0].ProviderID != google || result.Candidates[0].URL != "https://example.org/evidence" {
			t.Fatalf("focused query or candidate provenance lost: %v, %+v", browser.searches, result)
		}
	}
	explicit := c.Request{SchemaVersion: c.RequestSchema, Objective: "Bing検索", Query: "明示検索", Mode: "search_only", Provider: "bing_rss"}
	env := c.Envelope{
		TaskID: string(core.NewTaskID()), RunID: string(core.NewRunID()), TraceID: string(core.NewTraceID()),
		RequestID: string(core.NewRequestID()), Actor: "mio", DataScope: "user", OwnerID: "user:test", PolicyRevision: e.PolicyRevision,
	}
	result, err := e.Run(ctx, env, explicit)
	if result.Status == "succeeded" || len(result.Candidates) != 0 || len(alternateSearches) != 0 {
		t.Fatalf("explicit Bing route = %+v, %v, searches=%+v", result, err, alternateSearches)
	}
}

func TestOrdinarySearchResearchDoesNotAdvertiseFeedFallback(t *testing.T) {
	cfg := config.ResearchConfig{PermittedProviders: []string{"bing_rss", "bing_news_rss", "rss_atom", "searxng"}}
	routes, caps, err := configureResearchSources(cfg, coreresearch.NewAdapters(nil, nil, nil), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	var watch, ordinary bool
	for _, capability := range caps {
		switch capability.ProviderID {
		case "bing_rss", "bing_news_rss":
			t.Errorf("legacy RSS in capabilities: %+v", capability)
		case "rss_atom":
			watch = len(capability.SourceKinds) == 1 && capability.SourceKinds[0] == "rss" && !routes.discoveryEligible(engine.DiscoveryRequest{Provider: capability})
		case "searxng":
			ordinary = routes.discoveryEligible(engine.DiscoveryRequest{Provider: capability})
		}
	}
	if !watch || !ordinary {
		t.Fatalf("wrong provider scope: %+v", caps)
	}
}
