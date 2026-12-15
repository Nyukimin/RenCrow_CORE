package webgather

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type SearXNGProvider struct {
	BaseURL string
	Client  *http.Client
}

func NewSearXNGProvider(baseURL string) *SearXNGProvider {
	return &SearXNGProvider{BaseURL: baseURL}
}

// A pinned local service must not share the unscoped provider's query cache.
func (p *SearXNGProvider) SkipSearchCache() bool {
	u, err := url.Parse(strings.TrimSpace(p.BaseURL))
	return err == nil && u.Query().Has("strict_engines")
}

func (p *SearXNGProvider) Search(ctx context.Context, req modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
	base := strings.TrimSpace(p.BaseURL)
	if base == "" {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "searxng base URL is required")
	}
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return modulewebgather.SearchResponse{}, modulewebgather.WrapError(modulewebgather.ErrInvalidURL, "invalid searxng base URL", err)
	}
	if strings.TrimRight(u.Path, "/") == "" {
		u.Path = "/search"
	} else {
		u.Path = strings.TrimRight(u.Path, "/") + "/search"
	}
	q, queryErr := url.ParseQuery(u.RawQuery)
	strict := q.Has("strict_engines")
	if strict {
		if queryErr != nil || len(q) != 2 || len(q["strict_engines"]) != 1 || q.Get("strict_engines") != "1" ||
			len(q["engines"]) != 1 || !permittedRustXNGEngines(q.Get("engines")) ||
			(u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" {
			return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrInvalidURL, "invalid scoped search configuration")
		}
		if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
			return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrBlockedByPolicy, "scoped search endpoint must use a loopback IP")
		}
		limit := req.Limit
		if limit <= 0 {
			limit = modulewebgather.DefaultSearchLimit
		}
		q.Set("max_results", strconv.Itoa(min(limit, 20)))
	}
	q.Set("q", req.Query)
	q.Set("format", "json")
	if req.Language != "" {
		q.Set("language", req.Language)
	}
	u.RawQuery = q.Encode()
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	if strict {
		local := *client
		local.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		if local.Timeout <= 0 || local.Timeout > 15*time.Second {
			local.Timeout = 15 * time.Second
		}
		client = &local
	}
	start := time.Now()
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return modulewebgather.SearchResponse{}, modulewebgather.WrapError(modulewebgather.ErrInvalidURL, "failed to build searxng request", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	httpReq.Header.Set("User-Agent", "RenCrow-WebGather/0.1")
	resp, err := client.Do(httpReq)
	if err != nil {
		var timeout net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
			return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchTimeout, "searxng request timed out")
		}
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "searxng request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrRateLimited, "searxng returned 429")
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrBlockedByPolicy, "searxng access denied")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrHTTPStatus, fmt.Sprintf("searxng returned HTTP %d", resp.StatusCode))
	}
	var payload struct {
		Results []struct {
			URL     string `json:"url"`
			Title   string `json:"title"`
			Content string `json:"content"`
			Engine  string `json:"engine"`
		} `json:"results"`
		Unresponsive [][]string      `json:"unresponsive_engines"`
		Error        json.RawMessage `json:"error"`
	}
	const maxSearchResponse = 2 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSearchResponse+1))
	if err != nil {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "could not read searxng response")
	}
	if len(data) > maxSearchResponse {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrBodyTooLarge, "searxng response exceeds size limit")
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrExtractFailed, "failed to decode searxng JSON")
	}
	if v := strings.TrimSpace(string(payload.Error)); v != "" && v != "null" && v != "\"\"" {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "searxng reported an upstream error")
	}
	if payload.Results == nil {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrExtractFailed, "searxng response has no result list")
	}
	results := make([]modulewebgather.SearchResult, 0, len(payload.Results))
	for _, item := range payload.Results {
		candidate, err := url.Parse(strings.TrimSpace(item.URL))
		if err != nil || candidate.User != nil || candidate.Hostname() == "" || (candidate.Scheme != "https" && candidate.Scheme != "http") {
			continue
		}
		if strict && !slices.Contains(strings.Split(q.Get("engines"), ","), item.Engine) {
			return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrBlockedByPolicy, "scoped search returned an unapproved engine")
		}
		results = append(results, modulewebgather.SearchResult{
			URL:          strings.TrimSpace(item.URL),
			Title:        strings.TrimSpace(item.Title),
			Snippet:      strings.TrimSpace(item.Content),
			Rank:         len(results) + 1,
			SourceEngine: firstNonEmpty(strings.TrimSpace(item.Engine), "searxng"),
		})
		if req.Limit > 0 && len(results) >= req.Limit {
			break
		}
	}
	if len(results) == 0 && len(payload.Unresponsive) > 0 {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(searxngUpstreamCode(payload.Unresponsive), "searxng did not obtain results from the configured upstream")
	}
	if len(results) == 0 && len(payload.Results) > 0 {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrExtractFailed, "searxng returned no valid URLs")
	}
	return modulewebgather.SearchResponse{
		Query:    req.Query,
		Provider: "searxng",
		Results:  results,
		Diagnostics: map[string]any{
			"elapsed_ms":             time.Since(start).Milliseconds(),
			"cache_hit":              false,
			"error":                  "",
			"partial":                len(payload.Unresponsive) > 0,
			"upstream_failure_count": len(payload.Unresponsive),
		},
	}, nil
}

func permittedRustXNGEngines(list string) bool {
	// These are the only currently reviewed JSON search sources. arXiv has a
	// separate direct HTML route: its Atom API is not ordinary search.
	seen := map[string]bool{}
	for _, v := range strings.Split(list, ",") {
		if (v != "github" && v != "crossref") || seen[v] {
			return false
		}
		seen[v] = true
	}
	return len(seen) > 0
}

func searxngUpstreamCode(rows [][]string) modulewebgather.ErrorCode {
	code := modulewebgather.ErrFetchFailed
	for _, row := range rows {
		if len(row) != 2 {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(row[1])) {
		case "too many requests", "rate limited", "429":
			return modulewebgather.ErrRateLimited
		case "access denied", "captcha", "forbidden":
			code = modulewebgather.ErrBlockedByPolicy
		case "timeout", "timed out":
			if code == modulewebgather.ErrFetchFailed {
				code = modulewebgather.ErrFetchTimeout
			}
		}
	}
	return code
}
