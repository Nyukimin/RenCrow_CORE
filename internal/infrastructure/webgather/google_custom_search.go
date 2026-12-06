package webgather

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const (
	googleCustomSearchEndpoint = "https://customsearch.googleapis.com/customsearch/v1"
	googleCustomSearchMaxBody  = 1024 * 1024
)

type GoogleCustomSearchProvider struct {
	key      string
	engineID string
	client   *http.Client
}

func NewGoogleCustomSearchProvider(key, engineID string) *GoogleCustomSearchProvider {
	// One page and one fresh connection per invocation. The Google Cloud
	// project enforces the shared daily quota across all callers and restarts.
	return &GoogleCustomSearchProvider{
		key: key, engineID: engineID,
		client: &http.Client{
			Timeout:       10 * time.Second,
			Transport:     &http.Transport{DisableKeepAlives: true},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (p *GoogleCustomSearchProvider) Search(ctx context.Context, input modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
	result := modulewebgather.SearchResponse{Query: input.Query, Provider: modulewebgather.GoogleCustomSearchProvider}
	if p == nil || p.key == "" || p.engineID == "" {
		return result, modulewebgather.NewError(modulewebgather.ErrBlockedByPolicy, "Google Custom Search requires configured credentials")
	}
	query := strings.TrimSpace(input.Query)
	if query == "" || utf8.RuneCountInString(query) > 256 {
		return result, modulewebgather.NewError(modulewebgather.ErrInvalidURL, "Google Custom Search requires a query of at most 256 characters")
	}
	limit := input.Limit
	if limit <= 0 {
		limit = modulewebgather.DefaultSearchLimit
	}
	params := url.Values{"q": {query}, "cx": {p.engineID}, "num": {strconv.Itoa(min(limit, 10))}}
	if input.Language != "" {
		params.Set("hl", input.Language)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, googleCustomSearchEndpoint+"?"+params.Encode(), nil)
	if err != nil {
		return result, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google Custom Search request could not be created")
	}
	request.Header.Set("X-Goog-Api-Key", p.key)
	response, err := p.client.Do(request)
	if err != nil {
		// Client errors can include the query URL. Keep provider errors bounded.
		return result, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google Custom Search request failed")
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusTooManyRequests {
		return result, modulewebgather.NewError(modulewebgather.ErrRateLimited, "Google Custom Search quota or rate limit reached")
	}
	if response.StatusCode != http.StatusOK {
		return result, modulewebgather.NewError(modulewebgather.ErrHTTPStatus, "Google Custom Search HTTP "+strconv.Itoa(response.StatusCode))
	}
	var page struct {
		Kind  string `json:"kind"`
		Items []struct {
			Link  string `json:"link"`
			Title string `json:"title"`
		} `json:"items"`
	}
	if err := decodeBoundedDiscoveryJSON(response.Body, &page); err != nil || page.Kind != "customsearch#search" {
		return result, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google Custom Search returned an invalid result page")
	}
	seen := make(map[string]bool)
	for i, item := range page.Items[:min(len(page.Items), limit, 10)] {
		target, err := url.Parse(item.Link)
		if err != nil || target.User != nil || target.Hostname() == "" || (target.Scheme != "https" && target.Scheme != "http") || seen[item.Link] {
			continue
		}
		seen[item.Link] = true
		result.Results = append(result.Results, modulewebgather.SearchResult{
			URL: item.Link, Title: item.Title, Rank: i + 1, SourceEngine: result.Provider,
		})
	}
	return result, nil
}

func decodeBoundedDiscoveryJSON(reader io.Reader, response any) error {
	body, err := io.ReadAll(io.LimitReader(reader, googleCustomSearchMaxBody+1))
	if err != nil || len(body) > googleCustomSearchMaxBody {
		return modulewebgather.NewError(modulewebgather.ErrFetchFailed, "discovery response could not be read within the limit")
	}
	return json.Unmarshal(body, response)
}
