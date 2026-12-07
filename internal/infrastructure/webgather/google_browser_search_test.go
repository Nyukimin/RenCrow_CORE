package webgather

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/modules/browseractor"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type searchBrowserStub func(context.Context, browseractor.RunRequest) (browseractor.RunResponse, error)

func (f searchBrowserStub) Run(ctx context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
	return f(ctx, req)
}

func TestGoogleBrowserSearchHardCapsResults(t *testing.T) {
	provider := NewGoogleBrowserSearchProvider(searchBrowserStub(func(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
		page := &browseractor.Capture{Kind: "links", SourceURL: req.StartURL}
		for i := range 15 {
			page.Links = append(page.Links, browseractor.CaptureLink{
				URL: fmt.Sprintf("https://example.org/%d", i), Title: fmt.Sprintf("Result %d", i),
			})
		}
		return browseractor.RunResponse{Status: browseractor.StatusCompleted, FinalURL: req.StartURL,
			Actions: []browseractor.ActionResult{{Type: "capture", Status: browseractor.StatusCompleted, Capture: page}}}, nil
	}))
	got, err := provider.Search(context.Background(), modulewebgather.SearchRequest{Query: "query", Limit: 20})
	if err != nil || len(got.Results) != 10 {
		t.Fatalf("got %d results, want 10: %v", len(got.Results), err)
	}
}

func TestGoogleBrowserSearchCapturesOnlyFirstPage(t *testing.T) {
	query := "映画 本 & 著者"
	inViewport := true
	var artifactDir string
	provider := NewGoogleBrowserSearchProvider(searchBrowserStub(func(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
		artifactDir = req.ArtifactDir
		target, err := url.Parse(req.StartURL)
		if err != nil || target.Path != "/search" || target.Query().Get("q") != query || target.Query().Has("start") || target.Query().Get("hl") != "ja" {
			t.Fatalf("unexpected search URL %q", req.StartURL)
		}
		if !req.Headless || !req.MaskSecrets || req.SaveTrace || req.SaveScreenshot || req.ProfileID != "" || req.StorageStatePath != "" || req.ArtifactDir == "" ||
			len(req.AllowedOrigins) != 1 || req.AllowedOrigins[0] != GoogleBrowserSearchOrigin || len(req.Actions) != 2 ||
			req.Actions[0].Type != "open" || req.Actions[1].Type != "capture" || req.Actions[1].Value != "links" || !req.Actions[1].CaptureText {
			t.Fatalf("unexpected browser request %+v", req)
		}
		return browseractor.RunResponse{Status: browseractor.StatusCompleted, FinalURL: req.StartURL, Actions: []browseractor.ActionResult{{
			Type: "capture", Status: browseractor.StatusCompleted, Capture: &browseractor.Capture{
				Kind: "links", SourceURL: req.StartURL, Links: []browseractor.CaptureLink{
					{URL: "https://www.google.com/search?q=other", Title: "Related search"},
					{URL: "https://www.google.com/url?q=https%3A%2F%2Fexample.org%2Ffilm", Title: "Film", InViewport: &inViewport},
					{URL: "https://example.org/film#details", Title: "Duplicate"},
					{URL: "https://books.google.com/example", Title: "Book"},
					{URL: "https://user@example.org/invalid", Title: "Invalid"},
					{URL: "https://example.org/excess", Title: "Outside limit", InViewport: &inViewport},
				},
			},
		}}}, nil
	}))
	got, err := provider.Search(context.Background(), modulewebgather.SearchRequest{Query: query, Language: "ja", Limit: 2})
	if err != nil || len(got.Results) != 2 {
		t.Fatalf("search = %+v, %v", got, err)
	}
	if got.Browser == nil || got.Browser.PageState != "results" || len(got.Browser.Links) != 4 {
		t.Fatalf("browser observation = %+v", got.Browser)
	}
	link := got.Browser.Links[3]
	if link.Candidate || link.InViewport == nil || !*link.InViewport || link.URLSHA256 != fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("https://example.org/excess"))) {
		t.Fatalf("visible link excluded by candidate limit = %+v", link)
	}
	if _, err := os.Stat(artifactDir); !os.IsNotExist(err) {
		t.Fatalf("temporary browser receipts still exist: %v", err)
	}
	for index, want := range []string{"https://example.org/film", "https://books.google.com/example"} {
		item := got.Results[index]
		if item.URL != want || item.Rank != index+1 || item.SourceEngine != modulewebgather.GoogleBrowserSearchProvider {
			t.Fatalf("result %d = %+v", index, item)
		}
	}
}

func TestGoogleBrowserSearchSeparatesExplicitZeroFromFailures(t *testing.T) {
	const noResults = "Your search did not match any documents."
	for _, tc := range []struct {
		name, state, text string
		status            int
		succeeded         bool
		truncated         bool
	}{
		{name: "explicit zero", state: "no_results", text: noResults, status: http.StatusOK, succeeded: true},
		{name: "unproven zero", state: "unverified_empty", status: http.StatusOK},
		{name: "truncated", state: "filtered", text: noResults, status: http.StatusOK, truncated: true},
		{name: "failed HTTP", state: "http_error", text: noResults, status: http.StatusBadGateway},
		{name: "rate limited", state: "rate_limited", text: noResults, status: http.StatusTooManyRequests},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			provider := NewGoogleBrowserSearchProvider(searchBrowserStub(func(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
				calls++
				return browseractor.RunResponse{
					Status: browseractor.StatusCompleted, FinalURL: req.StartURL, DocumentHTTPStatus: tc.status,
					Actions: []browseractor.ActionResult{
						{Type: "capture", Status: browseractor.StatusCompleted, Capture: &browseractor.Capture{Kind: "links", SourceURL: req.StartURL, Truncated: tc.truncated, Text: tc.text}},
					},
				}, nil
			}))
			got, err := provider.Search(context.Background(), modulewebgather.SearchRequest{Query: "film"})
			if (err == nil) != tc.succeeded || got.Browser == nil || got.Browser.PageState != tc.state ||
				got.Browser.HTTPStatus != tc.status || len(got.Results) != 0 || calls != 1 {
				t.Fatalf("search = %+v / %+v, error = %v, calls = %d", got, got.Browser, err, calls)
			}
		})
	}
}

func TestGoogleBrowserSearchRecordsFailedPhaseWithoutRawError(t *testing.T) {
	for _, tc := range []struct {
		action, raw, state, code string
	}{
		{"open", "page.goto: net::ERR_EMPTY_RESPONSE at https://www.google.com/secret", "navigation_error", "ERR_EMPTY_RESPONSE"},
		{"capture", "locator.evaluate: Timeout 30000ms exceeded on private selector", "capture_failed", "timeout"},
	} {
		t.Run(tc.action, func(t *testing.T) {
			provider := NewGoogleBrowserSearchProvider(searchBrowserStub(func(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
				return browseractor.RunResponse{Status: browseractor.StatusFailed, FinalURL: req.StartURL,
					Actions: []browseractor.ActionResult{{Type: tc.action, Status: browseractor.StatusFailed, Error: tc.raw}},
				}, nil
			}))
			got, err := provider.Search(context.Background(), modulewebgather.SearchRequest{Query: "test"})
			if err == nil || got.Browser == nil || got.Browser.PageState != tc.state || got.Browser.ErrorCode != tc.code {
				t.Fatalf("browser observation = %+v, err = %v", got.Browser, err)
			}
		})
	}
}

func TestGoogleBrowserSearchRejectsMissingCaptureAndChangedPage(t *testing.T) {
	for _, scenario := range []string{"no capture", "challenge", "consent", "later page"} {
		t.Run(scenario, func(t *testing.T) {
			provider := NewGoogleBrowserSearchProvider(searchBrowserStub(func(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
				response := browseractor.RunResponse{Status: browseractor.StatusCompleted, FinalURL: req.StartURL}
				if scenario != "no capture" {
					captureURL := "https://www.google.com/sorry/index"
					switch scenario {
					case "challenge":
						response.DocumentHTTPStatus = http.StatusTooManyRequests
					case "consent":
						captureURL = "https://consent.google.com/"
					case "later page":
						captureURL = req.StartURL + "&start=10"
					}
					response.FinalURL = captureURL
					response.Actions = []browseractor.ActionResult{{Type: "capture", Status: "completed", Capture: &browseractor.Capture{Kind: "links", SourceURL: captureURL}}}
				}
				return response, nil
			}))
			got, err := provider.Search(context.Background(), modulewebgather.SearchRequest{Query: "film"})
			if err == nil || len(got.Results) != 0 {
				t.Fatalf("search = %+v, %v", got, err)
			}
			if scenario == "challenge" && (got.Browser == nil || got.Browser.PageState != "challenge" || got.Browser.HTTPStatus != http.StatusTooManyRequests) {
				t.Fatalf("challenge lost final HTTP evidence: %+v", got.Browser)
			}
		})
	}
}
