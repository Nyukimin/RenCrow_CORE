package webgather

import (
	"context"
	"testing"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type fakeSearchAndFetchSearcher struct {
	req  modulewebgather.SearchRequest
	resp modulewebgather.SearchResponse
	err  error
}

func (s *fakeSearchAndFetchSearcher) Search(_ context.Context, req modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
	s.req = req
	return s.resp, s.err
}

type fakeSearchAndFetchFetcher struct {
	reqs  []modulewebgather.FetchRequest
	resp  map[string]modulewebgather.FetchResponse
	errBy map[string]error
}

func (f *fakeSearchAndFetchFetcher) FetchURL(_ context.Context, req modulewebgather.FetchRequest) (modulewebgather.FetchResponse, error) {
	f.reqs = append(f.reqs, req)
	if err := f.errBy[req.URL]; err != nil {
		return f.resp[req.URL], err
	}
	return f.resp[req.URL], nil
}

func TestSearchAndFetchUseCaseKeepsFetchFailuresItemLevel(t *testing.T) {
	searcher := &fakeSearchAndFetchSearcher{resp: modulewebgather.SearchResponse{
		Query:    "RenCrow",
		Provider: "local_cache",
		Results: []modulewebgather.SearchResult{
			{URL: "https://example.com/ok", Title: "OK", Rank: 1},
			{URL: "https://example.com/fail", Title: "Fail", Rank: 2},
		},
		Diagnostics: map[string]any{"cache_hit": true, "error": ""},
	}}
	fetcher := &fakeSearchAndFetchFetcher{
		resp: map[string]modulewebgather.FetchResponse{
			"https://example.com/ok":   {URL: "https://example.com/ok", Status: "ok", StagingID: "stage-1"},
			"https://example.com/fail": {URL: "https://example.com/fail", Status: "failed", ErrorCode: modulewebgather.ErrFetchTimeout, ErrorMessage: "timeout"},
		},
		errBy: map[string]error{
			"https://example.com/fail": modulewebgather.NewError(modulewebgather.ErrFetchTimeout, "timeout"),
		},
	}
	resp, err := NewSearchAndFetchUseCase(searcher, fetcher).SearchAndFetch(context.Background(), modulewebgather.SearchAndFetchRequest{
		Query:           "RenCrow",
		Provider:        "local_cache",
		Limit:           2,
		MaxFetches:      2,
		Namespace:       "kb:research",
		StoreStaging:    false,
		StoreStagingSet: true,
	})
	if err != nil {
		t.Fatalf("SearchAndFetch failed: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("expected two items, got %+v", resp)
	}
	if resp.Diagnostics["fetch_error_cnt"] != 1 {
		t.Fatalf("expected item-level fetch error count, got %+v", resp.Diagnostics)
	}
	if resp.Items[1].Fetch.Status != "failed" || resp.Items[1].SearchResult.URL != "https://example.com/fail" {
		t.Fatalf("unexpected failed item: %+v", resp.Items[1])
	}
	if len(fetcher.reqs) != 2 || fetcher.reqs[0].StoreStaging {
		t.Fatalf("unexpected fetch requests: %+v", fetcher.reqs)
	}
}

func TestSearchAndFetchUseCaseSearchFailureFailsWholeRun(t *testing.T) {
	searchErr := modulewebgather.NewError(modulewebgather.ErrFetchFailed, "search failed")
	searcher := &fakeSearchAndFetchSearcher{
		resp: modulewebgather.SearchResponse{Diagnostics: map[string]any{"error": "search failed"}},
		err:  searchErr,
	}
	resp, err := NewSearchAndFetchUseCase(searcher, &fakeSearchAndFetchFetcher{}).SearchAndFetch(context.Background(), modulewebgather.SearchAndFetchRequest{Query: "x"})
	if err == nil {
		t.Fatal("expected search error")
	}
	if len(resp.Items) != 0 || resp.Diagnostics["error"] == "" {
		t.Fatalf("unexpected failure response: %+v", resp)
	}
}

func TestSearchAndFetchPassesW3MToResultPagesOnly(t *testing.T) {
	s := &fakeSearchAndFetchSearcher{resp: modulewebgather.SearchResponse{Provider: "searxng", Results: []modulewebgather.SearchResult{{URL: "https://example.org/book"}}}}
	f := &fakeSearchAndFetchFetcher{}
	_, err := NewSearchAndFetchUseCase(s, f).SearchAndFetch(t.Context(), modulewebgather.SearchAndFetchRequest{Query: "book", Provider: "searxng", Extractor: modulewebgather.W3MExtractor})
	if err != nil || s.req.Provider != "searxng" || len(f.reqs) != 1 || f.reqs[0].Extractor != modulewebgather.W3MExtractor || f.reqs[0].FetchProvider != modulewebgather.DefaultFetchProvider {
		t.Fatalf("wrong discovery or read route: %+v %+v %v", s.req, f.reqs, err)
	}
}

func TestSearchAndFetchBodyReceipt(t *testing.T) {
	const first = "https://example.com/first#one"
	const duplicate = "https://example.com/first#two"
	const distinct = "https://example.com/second"
	for _, tc := range []struct {
		name, want            string
		candidates            []modulewebgather.SearchResult
		firstBody, secondBody modulewebgather.FetchResponse
		errors                map[string]error
		bodyCount, errorCount int
	}{
		{"two_distinct_bodies", "body_available",
			[]modulewebgather.SearchResult{{URL: first}, {URL: duplicate}, {URL: distinct}},
			modulewebgather.FetchResponse{Status: "ok", TextExcerpt: "First actual document"},
			modulewebgather.FetchResponse{Status: "ok", TextExcerpt: "Second actual document"},
			nil, 2, 0},
		{"only_one_usable_body", "partial",
			[]modulewebgather.SearchResult{{URL: first}, {URL: distinct}},
			modulewebgather.FetchResponse{Status: "ok", TextExcerpt: "Actual document"},
			modulewebgather.FetchResponse{Status: "ok", TextExcerpt: "Unverified text", SecurityWarnings: []string{"untrusted document"}},
			nil, 1, 0},
		{"candidate_is_not_evidence", "body_unavailable",
			[]modulewebgather.SearchResult{{URL: first, Snippet: "Not the body"}, {URL: distinct, Snippet: "Not the body"}},
			modulewebgather.FetchResponse{Status: "ok", TextPreview: "Preview only"},
			modulewebgather.FetchResponse{Status: "failed", ErrorCode: modulewebgather.ErrRateLimited},
			nil, 0, 1},
		{"no_candidates", "no_candidates", nil, modulewebgather.FetchResponse{}, modulewebgather.FetchResponse{}, nil, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			searcher := &fakeSearchAndFetchSearcher{resp: modulewebgather.SearchResponse{Provider: "yacy", Results: tc.candidates}}
			fetcher := &fakeSearchAndFetchFetcher{resp: map[string]modulewebgather.FetchResponse{first: tc.firstBody, distinct: tc.secondBody}, errBy: tc.errors}
			resp, err := NewSearchAndFetchUseCase(searcher, fetcher).SearchAndFetch(t.Context(), modulewebgather.SearchAndFetchRequest{
				Query: "one known test query", Limit: 3, MaxFetches: 2, StoreStagingSet: true,
			})
			if err != nil || resp.Diagnostics["body_state"] != tc.want || resp.Diagnostics["body_available_cnt"] != tc.bodyCount || resp.Diagnostics["fetch_error_cnt"] != tc.errorCount {
				t.Fatalf("status=%v err=%v", resp.Diagnostics, err)
			}
			if len(resp.Items) != 0 && (len(resp.Items) != 2 || fetcher.reqs[0].URL != first || fetcher.reqs[1].URL != distinct) {
				t.Fatalf("fetch requests did not preserve ranked, distinct source URLs: %+v", fetcher.reqs)
			}
			if resp.Diagnostics["search_result_cnt"] != len(tc.candidates) {
				t.Fatalf("raw discovery count was changed: %+v", resp.Diagnostics)
			}
		})
	}
}
