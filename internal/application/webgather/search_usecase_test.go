package webgather

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type fakeSearchProvider struct {
	resp modulewebgather.SearchResponse
	err  error
}

func (p fakeSearchProvider) Search(context.Context, modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
	return p.resp, p.err
}

func TestSearchUseCaseSavesAndReadsCache(t *testing.T) {
	ctx := context.Background()
	store, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatalf("NewL1SQLiteStore failed: %v", err)
	}
	defer store.Close()
	cache := NewL1SearchCache(store)
	usecase := NewSearchUseCase(cache, map[string]modulewebgather.SearchProvider{
		"searxng": fakeSearchProvider{resp: modulewebgather.SearchResponse{
			Results: []modulewebgather.SearchResult{{URL: "https://example.com/a", Title: "RenCrow queue", Snippet: "LLM queue timeout", Rank: 1, SourceEngine: "test"}},
		}},
	})
	resp, err := usecase.Search(ctx, modulewebgather.SearchRequest{Query: "RenCrow queue", Provider: "searxng", Limit: 5})
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if len(resp.Results) != 1 || resp.Diagnostics["cache_hit"] != false {
		t.Fatalf("unexpected live response: %+v", resp)
	}
	cached, err := usecase.Search(ctx, modulewebgather.SearchRequest{Query: "RenCrow queue", Provider: "searxng", Limit: 5})
	if err != nil {
		t.Fatalf("cached Search failed: %v", err)
	}
	if len(cached.Results) != 1 || cached.Diagnostics["cache_hit"] != true {
		t.Fatalf("unexpected cached response: %+v", cached)
	}
	local, err := usecase.Search(ctx, modulewebgather.SearchRequest{Query: "timeout", Provider: "local_cache", Limit: 5})
	if err != nil {
		t.Fatalf("local cache Search failed: %v", err)
	}
	if len(local.Results) != 1 || local.Results[0].URL != "https://example.com/a" {
		t.Fatalf("unexpected local cache results: %+v", local)
	}
}

func TestSearchUseCaseUnconfiguredProviderFails(t *testing.T) {
	resp, err := NewSearchUseCase(nil, nil).Search(context.Background(), modulewebgather.SearchRequest{Query: "x", Provider: "searxng"})
	if err == nil {
		t.Fatal("expected unconfigured provider error")
	}
	if resp.Diagnostics["error"] == "" {
		t.Fatalf("expected diagnostic error: %+v", resp)
	}
}

func TestGoogleCustomSearchUsesLiveResultsInsteadOfCachedCandidates(t *testing.T) {
	ctx := t.Context()
	store, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cache := NewL1SearchCache(store)
	provider := modulewebgather.GoogleCustomSearchProvider
	const cachedURL = "https://example.org/old"
	const liveURL = "https://example.org/live"
	const query = "same query"
	if err := cache.Save(ctx, provider, query, []modulewebgather.SearchResult{{URL: cachedURL, Rank: 1}}, time.Hour); err != nil {
		t.Fatal(err)
	}
	usecase := NewSearchUseCase(cache, map[string]modulewebgather.SearchProvider{
		provider: fakeSearchProvider{resp: modulewebgather.SearchResponse{
			Results: []modulewebgather.SearchResult{{URL: liveURL, Rank: 1}},
		}},
	})
	got, err := usecase.Search(ctx, modulewebgather.SearchRequest{Provider: provider, Query: query})
	if err != nil || len(got.Results) != 1 || got.Results[0].URL != liveURL || got.Diagnostics["cache_hit"] != false {
		t.Fatalf("Google attempt did not return current provider results: %+v, err=%v", got, err)
	}
	results, hit, err := cache.Get(ctx, provider, query, time.Now().UTC())
	if err != nil || !hit || len(results) != 1 || results[0].URL != cachedURL {
		t.Fatalf("Google results unexpectedly changed cache: %+v, hit=%v, err=%v", results, hit, err)
	}
}

func TestOrdinarySearchNoFeedDefaultOrFallback(t *testing.T) {
	ctx := t.Context()
	provider := func(engine string) fakeSearchProvider {
		return fakeSearchProvider{resp: modulewebgather.SearchResponse{Results: []modulewebgather.SearchResult{{URL: "https://example.org/" + engine, SourceEngine: engine}}}}
	}
	feeds := map[string]modulewebgather.SearchProvider{"bing_rss": provider("bing_rss"), "bing_news_rss": provider("bing_news_rss"), "rss_atom": provider("rss_atom")}
	uc := NewSearchUseCase(nil, feeds)
	for _, id := range []string{"", "bing_rss", "bing_news_rss", "rss_atom"} {
		got, err := uc.Search(ctx, modulewebgather.SearchRequest{Query: "film", Provider: id, Namespace: "news:live", Freshness: "day"})
		if err == nil || got.Diagnostics["error"] == "" || len(got.Results) != 0 {
			t.Errorf("legacy provider %q available to ordinary search: %+v %v", id, got, err)
		}
	}
	feeds["yacy"] = provider("yacy")
	check := func(want string) {
		got, err := NewSearchAndFetchUseCase(uc, &fakeSearchAndFetchFetcher{}).SearchAndFetch(ctx, modulewebgather.SearchAndFetchRequest{Query: "film"})
		if err != nil || got.Provider != want || len(got.Items) != 1 || got.Items[0].SearchResult.SourceEngine != want {
			t.Errorf("expected configured %s, got %+v %v", want, got, err)
		}
	}
	check("yacy")
	feeds["searxng"] = provider("searxng")
	check("searxng")
	feeds["searxng"] = fakeSearchProvider{err: modulewebgather.NewError(modulewebgather.ErrRateLimited, "429")}
	if got, err := uc.Search(ctx, modulewebgather.SearchRequest{Query: "film"}); err == nil || searchErrorCode(err) != modulewebgather.ErrRateLimited || len(got.Results) > 0 {
		t.Errorf("failure replaced by fallback: %+v %v", got, err)
	}
	feeds["searxng"] = fakeSearchProvider{}
	if got, err := uc.Search(ctx, modulewebgather.SearchRequest{Query: "film"}); err != nil || got.Provider != "searxng" || len(got.Results) != 0 {
		t.Errorf("incorrect empty result: %+v %v", got, err)
	}
}

func TestOrdinarySearchRejectsFeedRowsInSitemapOrOldCache(t *testing.T) {
	ctx := t.Context()
	store, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "cache.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	cache := NewL1SearchCache(store)
	for _, id := range []string{"bing_rss", "bing_news_rss", "rss_atom", "sitemap"} {
		engine := ""
		if id == "sitemap" {
			engine = "rss_atom"
		}
		if err := cache.Save(ctx, id, "film", []modulewebgather.SearchResult{{URL: "https://example.org/film/" + id, SourceEngine: engine}}, time.Hour); err != nil {
			t.Fatal(err)
		}
	}
	uc := NewSearchUseCase(cache, map[string]modulewebgather.SearchProvider{"sitemap": fakeSearchProvider{resp: modulewebgather.SearchResponse{Results: []modulewebgather.SearchResult{{URL: "https://example.org/film", SourceEngine: "rss_atom"}}}}})
	for _, id := range []string{"local_cache", "bing_rss", "sitemap"} {
		for _, refresh := range []bool{false, true} {
			got, err := uc.Search(ctx, modulewebgather.SearchRequest{Provider: id, Query: "film", Refresh: refresh})
			if len(got.Results) != 0 || (id != "local_cache" && err == nil) {
				t.Errorf("feed contamination via %s refresh=%v: %+v err=%v", id, refresh, got, err)
			}
		}
	}
}

type uncachedSearchProvider struct{ fakeSearchProvider }

func (uncachedSearchProvider) SkipSearchCache() bool { return true }

func TestScopedSearchDoesNotReadOrReplaceLegacyCache(t *testing.T) {
	ctx := t.Context()
	db, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cache := NewL1SearchCache(db)
	const query = "fixed comparison"
	const legacy = "https://example.org/legacy"
	const scoped = "https://example.org/scoped"
	if err := cache.Save(ctx, "searxng", query, []modulewebgather.SearchResult{{URL: legacy, Rank: 1}}, time.Hour); err != nil {
		t.Fatal(err)
	}
	with := NewSearchUseCase(cache, map[string]modulewebgather.SearchProvider{"searxng": uncachedSearchProvider{fakeSearchProvider{resp: modulewebgather.SearchResponse{Results: []modulewebgather.SearchResult{{URL: scoped, Rank: 1}}}}}})
	req := modulewebgather.SearchRequest{Query: query, Provider: "searxng"}
	got, err := with.Search(ctx, req)
	if err != nil || len(got.Results) != 1 || got.Results[0].URL != scoped || got.Diagnostics["cache_hit"] != false {
		t.Fatalf("scoped response: %+v %v", got, err)
	}
	without := NewSearchUseCase(cache, map[string]modulewebgather.SearchProvider{"searxng": fakeSearchProvider{}})
	got, err = without.Search(ctx, req)
	if err != nil || len(got.Results) != 1 || got.Results[0].URL != legacy || got.Diagnostics["cache_hit"] != true {
		t.Fatalf("legacy response: %+v %v", got, err)
	}
}

func TestPartialSearXNGSearchDoesNotPopulateCache(t *testing.T) {
	ctx := t.Context()
	db, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	cache := NewL1SearchCache(db)
	u := NewSearchUseCase(cache, map[string]modulewebgather.SearchProvider{
		"searxng": fakeSearchProvider{resp: modulewebgather.SearchResponse{
			Results:     []modulewebgather.SearchResult{{URL: "https://go.dev/doc/", Rank: 1}},
			Diagnostics: map[string]any{"partial": true},
		}},
	})
	if got, err := u.Search(ctx, modulewebgather.SearchRequest{Provider: "searxng", Query: "public query"}); err != nil || len(got.Results) != 1 {
		t.Fatalf("partial response discarded: %+v %v", got, err)
	}
	if rows, hit, err := cache.Get(ctx, "searxng", "public query", time.Now()); err != nil || hit || len(rows) != 0 {
		t.Fatalf("partial response polluted cache: %v %v %+v", hit, err, rows)
	}
}
