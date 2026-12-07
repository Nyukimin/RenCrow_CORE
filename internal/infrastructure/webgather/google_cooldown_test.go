package webgather

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/modules/browseractor"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

func TestGoogleRestSurvivesRestartAndProbesOnce(t *testing.T) {
	for _, challenge := range []bool{false, true} {
		t.Run(fmt.Sprintf("challenge=%t", challenge), func(t *testing.T) {
			now := time.Date(2026, 12, 7, 14, 50, 0, 0, time.UTC)
			midnight := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
			wantUntil := midnight
			if !challenge {
				wantUntil = midnight.Add(10 * time.Minute)
			}
			root := t.TempDir()
			ctx := context.Background()
			request := wg.SearchRequest{Query: "first query"}
			calls := 0
			makeProvider := func(run searchBrowserStub) *GoogleBrowserSearchProvider {
				p := NewGoogleBrowserSearchProvider(run).WithPersistentCooldown(root)
				p.cooldown.now = func() time.Time { return now }
				return p
			}
			blockingResponse := func(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
				calls++
				if challenge {
					return browseractor.RunResponse{FinalURL: GoogleBrowserSearchOrigin + "/sorry/index", DocumentHTTPStatus: http.StatusOK}, nil
				}
				record := fmt.Sprintf("{\"url\":%q,\"method\":\"GET\",\"status\":429,\"resource_type\":\"document\",\"response_headers\":{\"Retry-After\":\"1200\"}}\n", req.StartURL)
				if err := os.WriteFile(filepath.Join(req.ArtifactDir, "network.jsonl"), []byte(record), 0o600); err != nil {
					t.Fatal(err)
				}
				return browseractor.RunResponse{FinalURL: req.StartURL, DocumentHTTPStatus: http.StatusTooManyRequests}, nil
			}
			first := makeProvider(blockingResponse)
			got, err := first.Search(ctx, request)
			if err == nil || got.Browser == nil || got.Browser.ErrorCode != "google_rest_today" || !got.Browser.RestUntil.Equal(wantUntil) {
				t.Fatalf("first restriction = %+v, %v", got.Browser, err)
			}
			raw, err := os.ReadFile(filepath.Join(root, googleCooldownFile))
			var state googleCooldownState
			if err != nil || json.Unmarshal(raw, &state) != nil || state.RestDate != "2026-12-07" || !state.Until.Equal(wantUntil) {
				t.Fatalf("state = %s, %v", raw, err)
			}
			second := makeProvider(blockingResponse)
			now = wantUntil.Add(-time.Nanosecond)
			got, err = second.Search(ctx, request)
			if err == nil || got.Browser.PageState != "cooldown" || got.Browser.ErrorCode != "google_rest_today" || calls != 1 {
				t.Fatalf("restart before expiry: calls=%d observation=%+v, %v", calls, got.Browser, err)
			}
			now = wantUntil
			var competingCode string
			probe := makeProvider(func(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
				calls++
				competing, _ := second.Search(ctx, request)
				competingCode = competing.Browser.ErrorCode
				return browseractor.RunResponse{FinalURL: req.StartURL, DocumentHTTPStatus: http.StatusTooManyRequests}, nil
			})
			got, err = probe.Search(ctx, request)
			if err == nil || competingCode != "probe_in_progress" || calls != 2 || !got.Browser.RestUntil.Equal(midnight.Add(24*time.Hour)) {
				t.Fatalf("probe = %+v, %v, competing=%q calls=%d", got.Browser, err, competingCode, calls)
			}
			now = midnight.Add(24 * time.Hour)
			recovered := makeProvider(func(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
				calls++
				return browseractor.RunResponse{
					Status: browseractor.StatusCompleted, FinalURL: req.StartURL, DocumentHTTPStatus: http.StatusOK,
					Actions: []browseractor.ActionResult{{Type: "capture", Status: browseractor.StatusCompleted,
						Capture: &browseractor.Capture{Kind: "links", SourceURL: req.StartURL, Text: "did not match any documents"}}},
				}, nil
			})
			for range 2 {
				if got, err := recovered.Search(ctx, request); err != nil || got.Browser.PageState != "no_results" {
					t.Fatalf("recovery = %+v, %v", got.Browser, err)
				}
			}
			if calls != 4 {
				t.Fatalf("Google calls = %d, want 4", calls)
			}
		})
	}
}

func TestGoogleIndexCacheExpiresAtConfiguredTTL(t *testing.T) {
	const key = "scoped exact query key"
	ctx := context.Background()
	root := t.TempDir()
	cache := NewGoogleIndexCache(root, 7*24*time.Hour)
	provider := wg.GoogleBrowserSearchProvider
	want := wg.SearchResult{URL: "https://example.org/one", Title: "One", Snippet: "Preview", Rank: 1, SourceEngine: provider}
	if err := cache.Save(ctx, provider, key, []wg.SearchResult{want}, 0); err != nil {
		t.Fatal(err)
	}
	var entry googleIndexEntry
	raw, err := os.ReadFile(cache.path(key))
	if err != nil || json.Unmarshal(raw, &entry) != nil {
		t.Fatalf("cache receipt = %s, %v", raw, err)
	}
	const ttl = 24 * time.Hour
	cache = NewGoogleIndexCache(root, ttl)
	results, hit, err := cache.Get(ctx, provider, key, entry.Fetched.Add(ttl-time.Nanosecond))
	if err != nil || !hit || len(results) != 1 || results[0] != want {
		t.Fatalf("before expiry = %+v, hit=%t, %v", results, hit, err)
	}
	if results, hit, err := cache.Get(ctx, provider, key, entry.Fetched.Add(ttl)); err != nil || hit || len(results) != 0 {
		t.Fatalf("at expiry = %+v, hit=%t, %v", results, hit, err)
	}
}
