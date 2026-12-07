package webgather

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/modules/browseractor"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const (
	GoogleBrowserSearchOrigin = "https://www.google.com"
	googleResultScope         = "#search"
)

var chromiumNavigationCode = regexp.MustCompile(`net::(ERR_[A-Z0-9_]{1,64})\b`)

type searchBrowserRunner interface {
	Run(context.Context, browseractor.RunRequest) (browseractor.RunResponse, error)
}

type GoogleBrowserSearchProvider struct {
	browser  searchBrowserRunner
	cooldown googleCooldown
}

func NewGoogleBrowserSearchProvider(browser searchBrowserRunner) *GoogleBrowserSearchProvider {
	return &GoogleBrowserSearchProvider{browser: browser, cooldown: googleCooldown{now: time.Now}}
}

func (p *GoogleBrowserSearchProvider) Search(ctx context.Context, req modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
	query := strings.TrimSpace(req.Query)
	if p == nil || p.browser == nil || query == "" {
		return modulewebgather.SearchResponse{}, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google browser search requires a browser and query")
	}
	if err := ctx.Err(); err != nil {
		return modulewebgather.SearchResponse{}, err
	}
	state, code := p.cooldown.begin()
	if code != "" {
		observation := &modulewebgather.BrowserSearchObservation{PageState: "cooldown", ErrorCode: code, HTTPStatus: state.LastHTTPStatus}
		state.annotate(observation)
		return modulewebgather.SearchResponse{Query: query, Provider: modulewebgather.GoogleBrowserSearchProvider, Browser: observation},
			modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google browser search: "+code)
	}
	var observation *modulewebgather.BrowserSearchObservation
	var retryAfter string
	defer func() { p.cooldown.finish(observation, retryAfter) }()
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
	startURL := GoogleBrowserSearchOrigin + "/search?" + params.Encode()

	response, err := p.browser.Run(ctx, browseractor.RunRequest{
		SchemaVersion:  browseractor.SchemaVersion,
		Goal:           "Read the first Google web search results page",
		StartURL:       startURL,
		Headless:       true,
		AllowedOrigins: []string{GoogleBrowserSearchOrigin},
		ArtifactDir:    artifacts,
		MaxActions:     2,
		MaskSecrets:    true,
		Actions: []browseractor.Action{
			{Type: "open"},
			{Type: "capture", Selector: googleResultScope, Value: "links", CaptureText: true, LinkSelector: "a[href]:has(h3)",
				LinkContainerSelector: ".MjjYud, .g", LinkSnippetSelector: "[data-sncf], .VwiC3b, .IsZvec"},
		},
	})
	observation = &modulewebgather.BrowserSearchObservation{HTTPStatus: response.DocumentHTTPStatus}
	search := modulewebgather.SearchResponse{Query: query, Provider: modulewebgather.GoogleBrowserSearchProvider, Browser: observation}
	fail := func(state string) (modulewebgather.SearchResponse, error) {
		observation.PageState = state
		return search, modulewebgather.NewError(modulewebgather.ErrFetchFailed, "Google browser search: "+state)
	}
	var links *browseractor.Capture
	openFailed := false
	for _, action := range response.Actions {
		if action.Type == "open" && action.Status == browseractor.StatusFailed {
			openFailed = true
			observation.ErrorCode = googleBrowserErrorCode(action.Error)
		}
		if action.Type == "capture" && action.Status == browseractor.StatusFailed {
			observation.ErrorCode = googleBrowserErrorCode(action.Error)
		}
		if action.Status != browseractor.StatusCompleted {
			continue
		}
		if capture := action.Capture; action.Type == "capture" && capture != nil && capture.Kind == "links" && googleFirstResultsPage(capture.SourceURL, query) {
			links = capture
		}
	}
	if page, parseErr := url.Parse(response.FinalURL); parseErr == nil && page.User == nil && page.Scheme == "https" {
		switch {
		case strings.EqualFold(page.Host, "consent.google.com") && observation.HTTPStatus != http.StatusTooManyRequests:
			return fail("consent")
		case strings.EqualFold(page.Host, "www.google.com") && strings.HasPrefix(page.Path, "/sorry/"):
			retryAfter = googleRetryAfterReceipt(artifacts, startURL, response.FinalURL)
			return fail("challenge")
		}
	}
	if observation.HTTPStatus == http.StatusTooManyRequests {
		retryAfter = googleRetryAfterReceipt(artifacts, startURL, response.FinalURL)
		return fail("rate_limited")
	}
	if ctx.Err() != nil {
		return modulewebgather.SearchResponse{}, ctx.Err()
	}
	if observation.HTTPStatus >= http.StatusBadRequest {
		return fail("http_error")
	}
	if openFailed {
		return fail("navigation_error")
	}
	if err != nil || response.Status != browseractor.StatusCompleted {
		return fail("capture_failed")
	}
	if !googleFirstResultsPage(response.FinalURL, query) {
		return fail("unexpected_page")
	}
	if links == nil {
		return fail("capture_failed")
	}
	observation.CaptureTruncated = links.Truncated
	search.Results, observation.Links = googleSearchResults(links.Links, req.Limit)
	switch {
	case len(search.Results) > 0:
		observation.PageState = "results"
	case len(observation.Links) == 0 && !links.Truncated && observation.HTTPStatus == http.StatusOK && googleExplicitNoResults(links.Text):
		observation.PageState = "no_results"
	case len(links.Links) > 0 || links.Truncated:
		return fail("filtered")
	default:
		return fail("unverified_empty")
	}
	search.Diagnostics = map[string]any{"capture_truncated": links.Truncated}
	return search, nil
}

func googleBrowserErrorCode(message string) string {
	if match := chromiumNavigationCode.FindStringSubmatch(message); len(match) == 2 {
		return match[1]
	}
	if strings.Contains(message, "Timeout ") && strings.Contains(message, "exceeded") {
		return "timeout"
	}
	return ""
}

func googleExplicitNoResults(text string) bool {
	return strings.Contains(text, "did not match any documents") ||
		strings.Contains(text, "に一致する情報は見つかりませんでした")
}

func googleFirstResultsPage(raw, query string) bool {
	page, err := url.Parse(raw)
	if err != nil || page.User != nil || page.Scheme != "https" || !strings.EqualFold(page.Host, "www.google.com") || page.Path != "/search" {
		return false
	}
	params := page.Query()
	return params.Get("q") == query && (params.Get("start") == "" || params.Get("start") == "0")
}

func googleSearchResults(links []browseractor.CaptureLink, limit int) ([]modulewebgather.SearchResult, []modulewebgather.BrowserSearchLinkObservation) {
	if limit <= 0 {
		limit = modulewebgather.DefaultSearchLimit
	}
	limit = min(limit, modulewebgather.GoogleBrowserResultLimit)
	results := make([]modulewebgather.SearchResult, 0, len(links))
	observed := make([]modulewebgather.BrowserSearchLinkObservation, 0, len(links))
	seen := make(map[string]bool, len(links))
	for _, link := range links {
		destination := googleResultURL(link.URL)
		title := strings.TrimSpace(link.Title)
		if destination == "" {
			continue
		}
		candidate := title != "" && !seen[destination] && len(results) < limit
		observed = append(observed, modulewebgather.BrowserSearchLinkObservation{
			URLSHA256:  fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(destination))),
			InViewport: link.InViewport, Candidate: candidate,
		})
		if !candidate {
			continue
		}
		seen[destination] = true
		results = append(results, modulewebgather.SearchResult{
			URL: destination, Title: title, Snippet: strings.TrimSpace(link.Snippet), Rank: len(results) + 1, SourceEngine: modulewebgather.GoogleBrowserSearchProvider,
		})
	}
	return results, observed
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
