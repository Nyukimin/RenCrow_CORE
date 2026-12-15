package webgather

import (
	"context"
	"errors"
	"log"
	"strings"
	"time"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type SearchCache interface {
	Get(ctx context.Context, provider string, query string, now time.Time) ([]modulewebgather.SearchResult, bool, error)
	Save(ctx context.Context, provider string, query string, results []modulewebgather.SearchResult, ttl time.Duration) error
	SearchLocal(ctx context.Context, query string, limit int, now time.Time) ([]modulewebgather.SearchResult, bool, error)
}

type SearchUseCase struct {
	providers   map[string]modulewebgather.SearchProvider
	cache       SearchCache
	googleIndex SearchCache
	now         func() time.Time
}

// WithGoogleIndexCache installs the scoped persistent index for Research.
func (u *SearchUseCase) WithGoogleIndexCache(cache SearchCache) *SearchUseCase {
	u.googleIndex = cache
	return u
}

func NewSearchUseCase(cache SearchCache, providers map[string]modulewebgather.SearchProvider) *SearchUseCase {
	if providers == nil {
		providers = map[string]modulewebgather.SearchProvider{}
	}
	return &SearchUseCase{
		providers: providers,
		cache:     cache,
		now:       func() time.Time { return time.Now().UTC() },
	}
}

func (u *SearchUseCase) Search(ctx context.Context, req modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
	req = normalizeSearchRequest(req)
	start := time.Now()
	log.Printf("web_gather.search_started provider=%s query_len=%d limit=%d", req.Provider, len([]rune(req.Query)), req.Limit)
	if strings.TrimSpace(req.Query) == "" {
		err := modulewebgather.NewError(modulewebgather.ErrInvalidURL, "query is required")
		return searchFailure(req, err, start), err
	}
	if u == nil {
		err := modulewebgather.NewError(modulewebgather.ErrFetchFailed, "web gather search usecase is not configured")
		return searchFailure(req, err, start), err
	}
	if req.Provider == modulewebgather.DefaultSearchProvider {
		switch {
		case u.providers["searxng"] != nil:
			req.Provider = "searxng"
		case u.providers["yacy"] != nil:
			req.Provider = "yacy"
		default:
			err := modulewebgather.NewError(modulewebgather.ErrFetchFailed, "ordinary search provider is not configured: set searxng or yacy, or supply a direct URL")
			return searchFailure(req, err, start), err
		}
	}
	if modulewebgather.IsFeedProvider(req.Provider) && !modulewebgather.FeedDiscoveryAllowed(ctx, req.Provider) {
		err := modulewebgather.NewError(modulewebgather.ErrBlockedByPolicy, "feed discovery is unavailable for ordinary search")
		return searchFailure(req, err, start), err
	}
	now := u.now()
	if req.Provider == "local_cache" {
		if u.cache == nil {
			err := modulewebgather.NewError(modulewebgather.ErrCacheError, "search cache is not configured")
			return searchFailure(req, err, start), err
		}
		results, hit, err := u.cache.SearchLocal(ctx, req.Query, req.Limit, now)
		if err != nil {
			wrapped := modulewebgather.WrapError(modulewebgather.ErrCacheError, "failed to search local cache", err)
			return searchFailure(req, wrapped, start), wrapped
		}
		results, err = searchCandidates(ctx, req.Provider, results)
		if err != nil {
			return searchFailure(req, err, start), err
		}
		resp := modulewebgather.SearchResponse{
			Query:    req.Query,
			Provider: req.Provider,
			Results:  nonNilSearchResults(limitSearchResults(results, req.Limit)),
			Diagnostics: map[string]any{
				"elapsed_ms": time.Since(start).Milliseconds(),
				"cache_hit":  hit,
				"error":      "",
			},
		}
		log.Printf("web_gather.search_completed provider=%s result_count=%d elapsed_ms=%d cache_hit=%t", req.Provider, len(resp.Results), time.Since(start).Milliseconds(), hit)
		return resp, nil
	}
	// A Google API search attempt in the Research trace records a provider
	// call in this run. Cached candidates cannot establish that provenance.
	cache := u.cache
	google := req.Provider == modulewebgather.GoogleBrowserSearchProvider
	if google {
		cache = u.googleIndex
		req.Query = strings.Join(strings.Fields(req.Query), " ")
		req.Limit = min(req.Limit, modulewebgather.GoogleBrowserResultLimit)
	}
	provider := u.providers[req.Provider]
	useCache := cache != nil && req.Provider != modulewebgather.GoogleCustomSearchProvider
	if scoped, ok := provider.(interface{ SkipSearchCache() bool }); ok && scoped.SkipSearchCache() {
		useCache = false
	}
	if useCache && (!req.Refresh || google) {
		results, hit, err := cache.Get(ctx, req.Provider, req.Query, now)
		if err != nil {
			if !google {
				wrapped := modulewebgather.WrapError(modulewebgather.ErrCacheError, "failed to read search cache", err)
				return searchFailure(req, wrapped, start), wrapped
			}
			log.Printf("web_gather.google_index_cache read_failed")
		}
		if hit {
			results, err = searchCandidates(ctx, req.Provider, results)
			if err != nil {
				return searchFailure(req, err, start), err
			}
			resp := modulewebgather.SearchResponse{
				Query:    req.Query,
				Provider: req.Provider,
				Results:  nonNilSearchResults(limitSearchResults(results, req.Limit)),
				Diagnostics: map[string]any{
					"elapsed_ms": time.Since(start).Milliseconds(),
					"cache_hit":  true,
					"error":      "",
				},
			}
			if google {
				resp.Browser = &modulewebgather.BrowserSearchObservation{PageState: "cached", CacheHit: true}
			}
			log.Printf("web_gather.search_completed provider=%s result_count=%d elapsed_ms=%d cache_hit=true", req.Provider, len(resp.Results), time.Since(start).Milliseconds())
			return resp, nil
		}
	}
	if google && req.CacheOnly {
		err := modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google browser search: google_rest_today")
		resp := searchFailure(req, err, start)
		resp.Browser = &modulewebgather.BrowserSearchObservation{PageState: "cooldown", ErrorCode: "google_rest_today"}
		return resp, err
	}
	if provider == nil {
		err := modulewebgather.NewError(modulewebgather.ErrFetchFailed, "search provider is not configured: "+req.Provider)
		return searchFailure(req, err, start), err
	}
	providerRequest := req
	if google && useCache {
		providerRequest.Limit = modulewebgather.GoogleBrowserResultLimit
	}
	resp, err := provider.Search(ctx, providerRequest)
	if err != nil {
		log.Printf("web_gather.search_failed provider=%s error_code=%s elapsed_ms=%d", req.Provider, searchErrorCode(err), time.Since(start).Milliseconds())
		failure := searchFailure(req, err, start)
		failure.Browser = resp.Browser
		return failure, err
	}
	resp.Results, err = searchCandidates(ctx, req.Provider, resp.Results)
	if err != nil {
		return searchFailure(req, err, start), err
	}
	resp.Query = req.Query
	resp.Provider = req.Provider
	resp.Results = nonNilSearchResults(limitSearchResults(resp.Results, providerRequest.Limit))
	if resp.Diagnostics == nil {
		resp.Diagnostics = map[string]any{}
	}
	resp.Diagnostics["elapsed_ms"] = time.Since(start).Milliseconds()
	resp.Diagnostics["cache_hit"] = false
	if _, ok := resp.Diagnostics["error"]; !ok {
		resp.Diagnostics["error"] = ""
	}
	partial, _ := resp.Diagnostics["partial"].(bool)
	if useCache && !partial && (len(resp.Results) > 0 || google && resp.Browser != nil && resp.Browser.PageState == "no_results") {
		if err := cache.Save(ctx, req.Provider, req.Query, resp.Results, 6*time.Hour); err != nil {
			if !google {
				wrapped := modulewebgather.WrapError(modulewebgather.ErrCacheError, "failed to save search cache", err)
				failure := searchFailure(req, wrapped, start)
				failure.Browser = resp.Browser
				return failure, wrapped
			}
			log.Printf("web_gather.google_index_cache write_failed")
		}
	}
	resp.Results = nonNilSearchResults(limitSearchResults(resp.Results, req.Limit))
	log.Printf("web_gather.search_completed provider=%s result_count=%d elapsed_ms=%d cache_hit=false", req.Provider, len(resp.Results), time.Since(start).Milliseconds())
	return resp, nil
}

func normalizeSearchRequest(req modulewebgather.SearchRequest) modulewebgather.SearchRequest {
	req.Query = strings.TrimSpace(req.Query)
	req.Provider = strings.TrimSpace(req.Provider)
	if req.Provider == "" {
		req.Provider = modulewebgather.DefaultSearchProvider
	}
	if req.Limit <= 0 {
		req.Limit = modulewebgather.DefaultSearchLimit
	}
	if req.Limit > 20 {
		req.Limit = 20
	}
	req.Language = strings.TrimSpace(req.Language)
	if req.Language == "" {
		req.Language = modulewebgather.DefaultSearchLanguage
	}
	req.Freshness = strings.TrimSpace(req.Freshness)
	if req.Freshness == "" {
		req.Freshness = modulewebgather.DefaultSearchFreshness
	}
	req.Namespace = strings.TrimSpace(req.Namespace)
	if req.Namespace == "" {
		req.Namespace = "kb:research"
	}
	return req
}

func limitSearchResults(results []modulewebgather.SearchResult, limit int) []modulewebgather.SearchResult {
	if limit <= 0 || len(results) <= limit {
		return results
	}
	return results[:limit]
}

func nonNilSearchResults(results []modulewebgather.SearchResult) []modulewebgather.SearchResult {
	if results == nil {
		return []modulewebgather.SearchResult{}
	}
	return results
}

func searchFailure(req modulewebgather.SearchRequest, err error, start time.Time) modulewebgather.SearchResponse {
	message := ""
	if err != nil {
		message = err.Error()
	}
	return modulewebgather.SearchResponse{
		Query:    req.Query,
		Provider: req.Provider,
		Results:  []modulewebgather.SearchResult{},
		Diagnostics: map[string]any{
			"elapsed_ms": time.Since(start).Milliseconds(),
			"cache_hit":  false,
			"error":      message,
		},
	}
}

func searchErrorCode(err error) modulewebgather.ErrorCode {
	var wgErr *modulewebgather.Error
	if errors.As(err, &wgErr) {
		return wgErr.Code
	}
	return modulewebgather.ErrFetchFailed
}

// The sitemap decoder also understands RSS/Atom. Check the real row source
// before displaying, caching or following URLs, including pre-policy rows.
func searchCandidates(ctx context.Context, provider string, rows []modulewebgather.SearchResult) ([]modulewebgather.SearchResult, error) {
	if modulewebgather.FeedDiscoveryAllowed(ctx, provider) || len(rows) == 0 {
		return rows, nil
	}
	out := make([]modulewebgather.SearchResult, 0, len(rows))
	for _, row := range rows {
		if !modulewebgather.IsFeedProvider(row.SourceEngine) {
			out = append(out, row)
		}
	}
	if len(out) == 0 {
		return nil, modulewebgather.NewError(modulewebgather.ErrBlockedByPolicy, "only feed results returned for ordinary search")
	}
	return out, nil
}
