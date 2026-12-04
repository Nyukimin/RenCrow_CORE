package webgather

import (
	"context"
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

func TestGoogleBrowserSearchCapturesOnlyFirstPage(t *testing.T) {
	query := "映画 本 & 著者"
	var artifactDir string
	provider := NewGoogleBrowserSearchProvider(searchBrowserStub(func(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
		artifactDir = req.ArtifactDir
		target, err := url.Parse(req.StartURL)
		if err != nil || target.Path != "/search" || target.Query().Get("q") != query || target.Query().Has("start") || target.Query().Get("hl") != "ja" {
			t.Fatalf("unexpected search URL %q", req.StartURL)
		}
		if !req.Headless || !req.MaskSecrets || req.SaveTrace || req.SaveScreenshot || req.ProfileID != "" || req.StorageStatePath != "" || req.ArtifactDir == "" ||
			len(req.AllowedOrigins) != 1 || req.AllowedOrigins[0] != GoogleBrowserSearchOrigin || len(req.Actions) != 2 ||
			req.Actions[0].Type != "open" || req.Actions[1].Type != "capture" || req.Actions[1].Value != "links" {
			t.Fatalf("unexpected browser request %+v", req)
		}
		return browseractor.RunResponse{Status: browseractor.StatusCompleted, FinalURL: req.StartURL, Actions: []browseractor.ActionResult{{
			Type: "capture", Status: browseractor.StatusCompleted, Capture: &browseractor.Capture{
				Kind: "links", SourceURL: req.StartURL, Links: []browseractor.CaptureLink{
					{URL: "https://www.google.com/search?q=other", Title: "Related search"},
					{URL: "https://www.google.com/url?q=https%3A%2F%2Fexample.org%2Ffilm", Title: "Film"},
					{URL: "https://example.org/film#details", Title: "Duplicate"},
					{URL: "https://books.google.com/example", Title: "Book"},
					{URL: "https://user@example.org/invalid", Title: "Invalid"},
					{URL: "https://example.org/excess", Title: "Outside limit"},
				},
			},
		}}}, nil
	}))
	got, err := provider.Search(context.Background(), modulewebgather.SearchRequest{Query: query, Language: "ja", Limit: 2})
	if err != nil || len(got.Results) != 2 {
		t.Fatalf("search = %+v, %v", got, err)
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

func TestGoogleBrowserSearchRejectsMissingCaptureAndChangedPage(t *testing.T) {
	for _, scenario := range []string{"no capture", "consent", "later page"} {
		t.Run(scenario, func(t *testing.T) {
			provider := NewGoogleBrowserSearchProvider(searchBrowserStub(func(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
				response := browseractor.RunResponse{Status: browseractor.StatusCompleted, FinalURL: req.StartURL}
				if scenario != "no capture" {
					captureURL := "https://www.google.com/sorry/index"
					if scenario == "later page" {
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
		})
	}
}
