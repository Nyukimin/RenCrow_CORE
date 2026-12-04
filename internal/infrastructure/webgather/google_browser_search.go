package webgather

import (
	"context"
	"net/url"
	"os"
	"strings"

	"github.com/Nyukimin/RenCrow_CORE/modules/browseractor"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const (
	GoogleBrowserSearchOrigin = "https://www.google.com"
	googleResultScope         = "#search"
)

type searchBrowserRunner interface {
	Run(context.Context, browseractor.RunRequest) (browseractor.RunResponse, error)
}

type GoogleBrowserSearchProvider struct {
	browser searchBrowserRunner
}

func NewGoogleBrowserSearchProvider(browser searchBrowserRunner) *GoogleBrowserSearchProvider {
	return &GoogleBrowserSearchProvider{browser: browser}
}

func (p *GoogleBrowserSearchProvider) Search(ctx context.Context, req modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
	query := strings.TrimSpace(req.Query)
	if p == nil || p.browser == nil || query == "" {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google browser search requires a browser and query")
	}
	params := url.Values{"q": {query}}
	if language := strings.TrimSpace(req.Language); language != "" {
		params.Set("hl", language)
	}

	// The Browser Actor writes network receipts containing the search URL.
	// Search candidates are retained by the calling owner under its own scope.
	artifacts, err := os.MkdirTemp("", "rencrow-google-search-")
	if err != nil {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google browser search could not allocate temporary receipts")
	}
	defer os.RemoveAll(artifacts)

	response, err := p.browser.Run(ctx, browseractor.RunRequest{
		SchemaVersion:  browseractor.SchemaVersion,
		Goal:           "Read the first Google web search results page",
		StartURL:       GoogleBrowserSearchOrigin + "/search?" + params.Encode(),
		Headless:       true,
		AllowedOrigins: []string{GoogleBrowserSearchOrigin},
		ArtifactDir:    artifacts,
		MaxActions:     2,
		MaskSecrets:    true,
		Actions: []browseractor.Action{
			{Type: "open"},
			{Type: "capture", Selector: googleResultScope, Value: "links"},
		},
	})
	if ctx.Err() != nil {
		return modulewebgather.SearchResponse{}, ctx.Err()
	}
	if err != nil || response.Status != browseractor.StatusCompleted || !googleFirstResultsPage(response.FinalURL, query) {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google browser did not complete the first results page")
	}
	for _, action := range response.Actions {
		capture := action.Capture
		if action.Type == "capture" && action.Status == browseractor.StatusCompleted &&
			capture != nil && capture.Kind == "links" && googleFirstResultsPage(capture.SourceURL, query) {
			return modulewebgather.SearchResponse{
				Query:       query,
				Provider:    modulewebgather.GoogleBrowserSearchProvider,
				Results:     googleSearchResults(capture.Links, req.Limit),
				Diagnostics: map[string]any{"capture_truncated": capture.Truncated},
			}, nil
		}
	}
	return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google browser did not return a first-page links capture")
}

func googleFirstResultsPage(raw, query string) bool {
	page, err := url.Parse(raw)
	if err != nil || page.User != nil || page.Scheme != "https" || !strings.EqualFold(page.Host, "www.google.com") || page.Path != "/search" {
		return false
	}
	params := page.Query()
	return params.Get("q") == query && (params.Get("start") == "" || params.Get("start") == "0")
}

func googleSearchResults(links []browseractor.CaptureLink, limit int) []modulewebgather.SearchResult {
	if limit <= 0 {
		limit = modulewebgather.DefaultSearchLimit
	}
	results := make([]modulewebgather.SearchResult, 0, len(links))
	seen := make(map[string]bool, len(links))
	for _, link := range links {
		destination := googleResultURL(link.URL)
		title := strings.TrimSpace(link.Title)
		if destination == "" || title == "" || seen[destination] {
			continue
		}
		seen[destination] = true
		results = append(results, modulewebgather.SearchResult{
			URL: destination, Title: title, Rank: len(results) + 1, SourceEngine: modulewebgather.GoogleBrowserSearchProvider,
		})
		if len(results) >= limit {
			break
		}
	}
	return results
}

func googleResultURL(raw string) string {
	target, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if target.Scheme == "https" && target.User == nil && googleNavigationHost(target.Host) && target.Path == "/url" {
		destination := target.Query().Get("url")
		if destination == "" {
			destination = target.Query().Get("q")
		}
		target, err = url.Parse(destination)
	}
	if err != nil || target.User != nil || target.Hostname() == "" ||
		(target.Scheme != "http" && target.Scheme != "https") || googleNavigationHost(target.Hostname()) {
		return ""
	}
	target.Fragment = ""
	return target.String()
}

func googleNavigationHost(host string) bool {
	switch strings.ToLower(host) {
	case "google.com", "www.google.com", "accounts.google.com", "consent.google.com", "support.google.com":
		return true
	default:
		return false
	}
}
