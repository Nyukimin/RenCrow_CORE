package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/newsbrief"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

type fakeWebGatherToolFetcher struct {
	req  modulewebgather.FetchRequest
	resp modulewebgather.FetchResponse
	err  error
}

type fakeWebGatherToolSearcher struct {
	req  modulewebgather.SearchRequest
	resp modulewebgather.SearchResponse
	err  error
}

type fakeWebGatherToolSearchAndFetcher struct {
	req  modulewebgather.SearchAndFetchRequest
	resp modulewebgather.SearchAndFetchResponse
	err  error
}

func (s *fakeWebGatherToolSearcher) Search(_ context.Context, req modulewebgather.SearchRequest) (modulewebgather.SearchResponse, error) {
	s.req = req
	return s.resp, s.err
}

func (s *fakeWebGatherToolSearchAndFetcher) SearchAndFetch(_ context.Context, req modulewebgather.SearchAndFetchRequest) (modulewebgather.SearchAndFetchResponse, error) {
	s.req = req
	return s.resp, s.err
}

func (f *fakeWebGatherToolFetcher) FetchURL(_ context.Context, req modulewebgather.FetchRequest) (modulewebgather.FetchResponse, error) {
	f.req = req
	return f.resp, f.err
}

func TestToolRunnerListToolsReflectsLateWebGatherRegistration(t *testing.T) {
	runner := NewToolRunner(ToolRunnerConfig{})
	runner.WithWebGatherFetcher(&fakeWebGatherToolFetcher{}).
		WithWebGatherSearcher(&fakeWebGatherToolSearcher{}).
		WithWebGatherSearchAndFetcher(&fakeWebGatherToolSearchAndFetcher{})
	metas, err := runner.ListTools(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"web_gather.fetch": false, "web_gather.search": false, "web_gather.search_and_fetch": false}
	for _, meta := range metas {
		if _, ok := want[meta.ToolID]; ok {
			want[meta.ToolID] = true
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("late tool %q is missing", name)
		}
	}
}

func TestToolRunner_WebGatherFetchV2(t *testing.T) {
	fetcher := &fakeWebGatherToolFetcher{resp: modulewebgather.FetchResponse{
		Status:           "ok",
		URL:              "https://example.com",
		FinalURL:         "https://example.com",
		StagingID:        "stage-1",
		ValidationStatus: "pending",
	}}
	runner := NewToolRunner(ToolRunnerConfig{WebGatherFetcher: fetcher})
	resp, err := runner.ExecuteV2(context.Background(), "web_gather.fetch", map[string]any{
		"url":       "https://example.com",
		"namespace": "kb:web",
		"policy": map[string]any{
			"request_timeout_ms": 1000,
			"max_body_bytes":     4096,
			"max_redirects":      2,
		},
	})
	if err != nil {
		t.Fatalf("ExecuteV2 failed: %v", err)
	}
	if resp.IsError() {
		t.Fatalf("expected success, got %v", resp.Error)
	}
	if fetcher.req.Namespace != "kb:web" || fetcher.req.Policy.RequestTimeout.Milliseconds() != 1000 {
		t.Fatalf("unexpected request: %+v", fetcher.req)
	}
}

func TestToolRunner_WebGatherFetchV2AllowsWebwrightProvider(t *testing.T) {
	fetcher := &fakeWebGatherToolFetcher{resp: modulewebgather.FetchResponse{Status: "ok", URL: "https://example.com"}}
	runner := NewToolRunner(ToolRunnerConfig{WebGatherFetcher: fetcher})
	resp, err := runner.ExecuteV2(context.Background(), "web_gather.fetch", map[string]any{
		"url":            "https://example.com",
		"fetch_provider": "webwright",
	})
	if err != nil {
		t.Fatalf("ExecuteV2 failed: %v", err)
	}
	if resp.IsError() {
		t.Fatalf("expected success, got %v", resp.Error)
	}
	if fetcher.req.FetchProvider != "webwright" {
		t.Fatalf("expected webwright fetch provider, got %+v", fetcher.req)
	}
}

func TestToolRunner_WebGatherFetchMetadataRegistered(t *testing.T) {
	runner := NewToolRunner(ToolRunnerConfig{WebGatherFetcher: &fakeWebGatherToolFetcher{}})
	metas, err := runner.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	for _, meta := range metas {
		if meta.ToolID == "web_gather.fetch" {
			if meta.Category != "query" || meta.Parameters == nil {
				t.Fatalf("unexpected metadata: %+v", meta)
			}
			return
		}
	}
	t.Fatal("web_gather.fetch metadata not registered")
}

func TestToolRunner_WebGatherSearchV2(t *testing.T) {
	searcher := &fakeWebGatherToolSearcher{resp: modulewebgather.SearchResponse{
		Query:    "RenCrow",
		Provider: "local_cache",
		Results:  []modulewebgather.SearchResult{{URL: "https://example.com", Title: "Example", Rank: 1}},
		Diagnostics: map[string]any{
			"elapsed_ms": int64(1),
			"cache_hit":  true,
			"error":      "",
		},
	}}
	runner := NewToolRunner(ToolRunnerConfig{WebGatherSearcher: searcher})
	resp, err := runner.ExecuteV2(context.Background(), "web_gather.search", map[string]any{
		"query":    "RenCrow",
		"provider": "local_cache",
		"limit":    3,
	})
	if err != nil {
		t.Fatalf("ExecuteV2 failed: %v", err)
	}
	if resp.IsError() {
		t.Fatalf("expected success, got %v", resp.Error)
	}
	if searcher.req.Query != "RenCrow" || searcher.req.Limit != 3 {
		t.Fatalf("unexpected request: %+v", searcher.req)
	}
}

func TestOrdinarySearchRunnerRefusesFeedInputsAndHidesThem(t *testing.T) {
	search := &fakeWebGatherToolSearcher{}
	both := &fakeWebGatherToolSearchAndFetcher{}
	runner := NewToolRunner(ToolRunnerConfig{WebGatherSearcher: search, WebGatherSearchFetch: both})
	metas, err := runner.ListTools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, meta := range metas {
		if meta.ToolID != "web_gather.search" && meta.ToolID != "web_gather.search_and_fetch" {
			continue
		}
		count++
		raw, _ := json.Marshal(meta.Parameters)
		for _, id := range []string{"bing_rss", "bing_news_rss", "rss_atom"} {
			if strings.Contains(string(raw), id) || strings.Contains(meta.Description, "Bing RSS") {
				t.Errorf("advertised feed %s for %s", id, meta.ToolID)
			}
			resp, err := runner.ExecuteV2(t.Context(), meta.ToolID, map[string]any{"query": "film", "provider": id, "freshness": "day", "namespace": "news:live"})
			if err != nil || !resp.IsError() {
				t.Errorf("%s accepted %s: %+v %v", meta.ToolID, id, resp, err)
			}
		}
	}
	if count != 2 || search.req.Query != "" || both.req.Query != "" {
		t.Errorf("bad metadata or unexpected dispatch: %d %+v %+v", count, search.req, both.req)
	}
}

func TestOrdinarySearchNewsCollectorRemainsSeparate(t *testing.T) {
	both := &fakeWebGatherToolSearchAndFetcher{resp: modulewebgather.SearchAndFetchResponse{Items: []modulewebgather.SearchAndFetchItem{{SearchResult: modulewebgather.SearchResult{URL: "https://example.org/news", Snippet: "feed only"}, Fetch: modulewebgather.FetchResponse{Status: "ok"}}}}}
	runner := NewToolRunner(ToolRunnerConfig{WebGatherSearchFetch: both})
	brief, err := newsbrief.NewToolCollectorWithProvider(runner, "bing_news_rss").Collect(t.Context(), "今日のニュース", time.Now())
	if err != nil || both.req.Provider != "bing_news_rss" || len(brief.Items) != 1 || brief.Items[0].SourceReadStatus != "search_result_only" || brief.Items[0].Summary != "" || brief.Status != "partial" {
		t.Fatalf("live discovery mislabeled as evidence: %+v %+v %v", both.req, brief, err)
	}
}

func TestToolRunner_WebGatherSearchMetadataRegistered(t *testing.T) {
	runner := NewToolRunner(ToolRunnerConfig{WebGatherSearcher: &fakeWebGatherToolSearcher{}})
	metas, err := runner.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	for _, meta := range metas {
		if meta.ToolID == "web_gather.search" {
			if meta.Category != "query" || meta.Parameters == nil {
				t.Fatalf("unexpected metadata: %+v", meta)
			}
			return
		}
	}
	t.Fatal("web_gather.search metadata not registered")
}

func TestToolRunner_WebGatherSearchAndFetchV2(t *testing.T) {
	searchAndFetcher := &fakeWebGatherToolSearchAndFetcher{resp: modulewebgather.SearchAndFetchResponse{
		Query:    "RenCrow",
		Provider: "local_cache",
		Items: []modulewebgather.SearchAndFetchItem{{
			SearchResult: modulewebgather.SearchResult{URL: "https://example.com", Title: "Example", Rank: 1},
			Fetch:        modulewebgather.FetchResponse{URL: "https://example.com", Status: "ok", StagingID: "stage-1"},
		}},
		Diagnostics: map[string]any{"fetch_error_cnt": 0, "error": ""},
	}}
	runner := NewToolRunner(ToolRunnerConfig{WebGatherSearchFetch: searchAndFetcher})
	resp, err := runner.ExecuteV2(context.Background(), "web_gather.search_and_fetch", map[string]any{
		"query":         "RenCrow",
		"provider":      "local_cache",
		"limit":         4,
		"max_fetches":   2,
		"store_staging": false,
	})
	if err != nil {
		t.Fatalf("ExecuteV2 failed: %v", err)
	}
	if resp.IsError() {
		t.Fatalf("expected success, got %v", resp.Error)
	}
	if searchAndFetcher.req.Query != "RenCrow" || searchAndFetcher.req.MaxFetches != 2 || searchAndFetcher.req.StoreStaging {
		t.Fatalf("unexpected request: %+v", searchAndFetcher.req)
	}
}

func TestToolRunner_WebGatherSearchAndFetchV2AllowsWebwrightProvider(t *testing.T) {
	searchAndFetcher := &fakeWebGatherToolSearchAndFetcher{resp: modulewebgather.SearchAndFetchResponse{
		Query:       "RenCrow",
		Provider:    "local_cache",
		Diagnostics: map[string]any{"error": ""},
	}}
	runner := NewToolRunner(ToolRunnerConfig{WebGatherSearchFetch: searchAndFetcher})
	resp, err := runner.ExecuteV2(context.Background(), "web_gather.search_and_fetch", map[string]any{
		"query":          "RenCrow",
		"provider":       "local_cache",
		"fetch_provider": "webwright",
	})
	if err != nil {
		t.Fatalf("ExecuteV2 failed: %v", err)
	}
	if resp.IsError() {
		t.Fatalf("expected success, got %v", resp.Error)
	}
	if searchAndFetcher.req.FetchProvider != "webwright" {
		t.Fatalf("expected webwright fetch provider, got %+v", searchAndFetcher.req)
	}
}

func TestToolRunner_WebGatherSearchAndFetchMetadataRegistered(t *testing.T) {
	runner := NewToolRunner(ToolRunnerConfig{WebGatherSearchFetch: &fakeWebGatherToolSearchAndFetcher{}})
	metas, err := runner.ListTools(context.Background())
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	for _, meta := range metas {
		if meta.ToolID == "web_gather.search_and_fetch" {
			if meta.Category != "query" || meta.Parameters == nil {
				t.Fatalf("unexpected metadata: %+v", meta)
			}
			return
		}
	}
	t.Fatal("web_gather.search_and_fetch metadata not registered")
}

// Both existing tools advertise and pass the same extractor option.
func TestW3MWebGatherToolRoutes(t *testing.T) {
	f := &fakeWebGatherToolFetcher{resp: modulewebgather.FetchResponse{Status: "ok"}}
	sf := &fakeWebGatherToolSearchAndFetcher{}
	r := NewToolRunner(ToolRunnerConfig{WebGatherFetcher: f, WebGatherSearchFetch: sf})
	metas, err := r.ListTools(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, m := range metas {
		switch m.ToolID {
		case "web_gather.fetch", "web_gather.search_and_fetch":
			count++
			raw, err := json.Marshal(m.Parameters)
			if err != nil || !strings.Contains(string(raw), "\"w3m\"") {
				t.Fatalf("schema %s missing w3m: %s", m.ToolID, raw)
			}
			result, err := r.ExecuteV2(t.Context(), m.ToolID, map[string]any{"url": "https://example.org/book", "query": "book", "extractor": "w3m", "store_staging": false})
			if err != nil || result.IsError() {
				t.Fatalf("%s rejected w3m: %+v %v", m.ToolID, result, err)
			}
		}
	}
	if count != 2 || f.req.Extractor != modulewebgather.W3MExtractor || sf.req.Extractor != modulewebgather.W3MExtractor {
		t.Fatalf("missing extractor forwarding: %d %+v %+v", count, f.req, sf.req)
	}
}
