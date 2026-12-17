package webgather

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type YaCyProvider struct {
	baseURL string
	client  *http.Client
}

func NewYaCyProvider(baseURL string) *YaCyProvider {
	return &YaCyProvider{baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/")}
}

func (p *YaCyProvider) Search(ctx context.Context, req modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
	if p == nil || strings.TrimSpace(p.baseURL) == "" {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "yacy base url is not configured")
	}
	endpoint, err := url.Parse(p.baseURL + "/yacysearch.json")
	if err != nil {
		return modulewebgather.SearchResponse{}, modulewebgather.WrapError(modulewebgather.ErrInvalidURL, "invalid yacy base url", err)
	}
	q := endpoint.Query()
	q.Set("query", req.Query)
	q.Set("maximumRecords", strconv.Itoa(req.Limit))
	q.Set("contentdom", "text")
	endpoint.RawQuery = q.Encode()

	client := p.client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return modulewebgather.SearchResponse{}, modulewebgather.WrapError(modulewebgather.ErrInvalidURL, "failed to build yacy request", err)
	}
	httpReq.Header.Set("User-Agent", "RenCrow-WebGather/0.1")
	resp, err := client.Do(httpReq)
	if err != nil {
		return modulewebgather.SearchResponse{}, modulewebgather.WrapError(modulewebgather.ErrFetchFailed, "failed to query yacy", err)
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrRateLimited, "yacy returned 429")
	case http.StatusUnauthorized, http.StatusForbidden:
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrBlockedByPolicy, "yacy access denied")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrHTTPStatus, fmt.Sprintf("yacy returned HTTP %d", resp.StatusCode))
	}
	const maxSearchResponse = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxSearchResponse+1))
	if err != nil {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "could not read yacy response")
	}
	if len(raw) > maxSearchResponse {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrBodyTooLarge, "yacy response exceeds size limit")
	}
	var payload yacySearchPayload
	if err := json.Unmarshal(raw, &payload); err != nil || len(payload.Channels) == 0 {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrExtractFailed, "invalid yacy result document")
	}
	for _, channel := range payload.Channels {
		if channel.Items == nil {
			return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrExtractFailed, "yacy response has no item list")
		}
	}
	results := make([]modulewebgather.SearchResult, 0)
	seen := make(map[string]bool)
	hadItems := false
channels:
	for _, ch := range payload.Channels {
		for _, item := range ch.Items {
			hadItems = true
			link := strings.TrimSpace(item.Link)
			// This is only a discovery result; the Fetcher retains control
			// over which hosts and network addresses can be contacted.
			key, err := modulewebgather.NormalizeURL(link, true)
			if err != nil || seen[key] {
				continue
			}
			seen[key] = true
			results = append(results, modulewebgather.SearchResult{
				URL:          link,
				Title:        strings.TrimSpace(item.Title),
				Snippet:      strings.TrimSpace(item.Description),
				Rank:         len(results) + 1,
				SourceEngine: "yacy",
			})
			if req.Limit > 0 && len(results) >= req.Limit {
				break channels
			}
		}
	}
	if hadItems && len(results) == 0 {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrExtractFailed, "yacy returned no valid URLs")
	}
	return modulewebgather.SearchResponse{
		Query:    req.Query,
		Provider: req.Provider,
		Results:  results,
		Diagnostics: map[string]any{
			"cache_hit": false,
			"error":     "",
			"base_url":  p.baseURL,
		},
	}, nil
}

type yacySearchPayload struct {
	Channels []struct {
		Items []struct {
			Title       string `json:"title"`
			Link        string `json:"link"`
			Description string `json:"description"`
		} `json:"items"`
	} `json:"channels"`
}
