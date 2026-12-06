package main

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	webgatherapp "github.com/Nyukimin/RenCrow_CORE/internal/application/webgather"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	webgatherinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	"github.com/Nyukimin/RenCrow_CORE/modules/core"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/provider"
)

type publicIndexFixture func(context.Context, string) ([]string, string, error)

func (f publicIndexFixture) SearchURLs(ctx context.Context, query string) ([]string, string, error) {
	return f(ctx, query)
}

type publicBodyFixture func(context.Context, wg.FetchRequest) (wg.FetchResponse, error)

func (f publicBodyFixture) FetchURL(ctx context.Context, request wg.FetchRequest) (wg.FetchResponse, error) {
	return f(ctx, request)
}

func TestPublicWebFallbackCommitsOnlyBodyExcerptWithExactReadback(t *testing.T) {
	ctx := context.Background()
	google := wg.GoogleBrowserSearchProvider
	const discoveryURL = "https://fresh-example.org/releases/2_6_1"
	const bodyURL = discoveryURL + ".html"
	const linkedURL = "https://fresh-example.org/instructions"
	const fact = "QUASAR instructions now accept orbital values"
	const question = "ExampleTool 2.6.1ではQUASARの引数がどう変わったの？ 出典も教えて。"
	cfg := &config.Config{Research: config.ResearchConfig{
		Enabled: true, ArtifactRoot: t.TempDir(), MediaWikiSite: "ja",
		PermittedProviders: []string{google, provider.MediaWikiID, wg.PublicWebSearchProvider},
	}}
	l1, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l1.Close() })
	search := webgatherapp.NewSearchUseCase(nil, map[string]wg.SearchProvider{
		google: webgatherinfra.NewGoogleBrowserSearchProvider(&researchBrowserSearchFixture{empty: true}),
	})
	e, store, err := buildResearchEngine(cfg, search, researchTestFetcher{}, l1)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	routes := e.Ports.Discovery.(*researchSources)
	routes.sources[provider.MediaWikiID], err = provider.NewMediaWiki("ja", provider.Policy{}, wikiResearchTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"query":{"pages":[]}}`))}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	fullBody := strings.Repeat("unrelated material ", 128) + fact + strings.Repeat(" later notes", 164)
	routes.publicWeb.index = publicIndexFixture(func(_ context.Context, query string) ([]string, string, error) {
		if query != "ExampleTool 2.6.1 QUASAR" {
			t.Fatalf("unexpected query %q", query)
		}
		return []string{discoveryURL}, "", nil
	})
	routes.publicWeb.fetcher = publicBodyFixture(func(_ context.Context, req wg.FetchRequest) (wg.FetchResponse, error) {
		if req.StoreStaging || !req.StoreStagingSet || req.Extractor != wg.PublicExcerptExtractor {
			t.Fatalf("unexpected transient fetch: %+v", req)
		}
		switch req.URL {
		case discoveryURL:
			return wg.FetchResponse{Status: "ok", HTTPStatus: 200, FinalURL: bodyURL, ExtractedText: fullBody, RawHash: wg.SHA256Text(fullBody),
				BodyLinks: []wg.BodyLink{{URL: "https://unapproved.example/instructions", Label: "QUASAR instructions"}, {URL: linkedURL, Label: "QUASAR instructions"}}}, nil
		case linkedURL:
			const detail = "Before version 2.6.1 QUASAR did not accept orbital values. Current versions support them."
			return wg.FetchResponse{Status: "ok", HTTPStatus: 200, FinalURL: linkedURL, ExtractedText: detail, RawHash: wg.SHA256Text(detail),
				BodyLinks: []wg.BodyLink{{URL: linkedURL + "/recursive", Label: "QUASAR"}}}, nil
		default:
			t.Fatalf("unexpected fetch %s", req.URL)
			return wg.FetchResponse{}, nil
		}
	})
	request := c.Request{SchemaVersion: c.RequestSchema, Objective: question, Query: question, Mode: "collect", SourceKinds: []string{"web"}}
	env := c.Envelope{
		TaskID: string(core.NewTaskID()), RunID: string(core.NewRunID()), TraceID: string(core.NewTraceID()), RequestID: string(core.NewRequestID()),
		Actor: "mio", DataScope: "user", OwnerID: "user:test", PolicyRevision: e.PolicyRevision,
	}
	result, err := e.Run(ctx, env, request)
	if err != nil || result.Status != "succeeded" || len(result.Receipts) != 2 || len(result.SearchPath) != 3 ||
		result.SearchPath[0].ProviderID != google || result.SearchPath[1].ProviderID != provider.MediaWikiID || result.SearchPath[2].ProviderID != wg.PublicWebSearchProvider {
		t.Fatalf("research result = %+v, %v", result, err)
	}
	record, err := store.Load(ctx, result.RunID)
	if err != nil || record.Collection == nil || len(record.Collection.Documents) != 2 {
		t.Fatalf("collection receipt = %+v, %v", record.Collection, err)
	}
	if len(result.Candidates) != 2 || result.Candidates[1].URL != linkedURL || result.Candidates[1].LinkedFrom != bodyURL {
		t.Fatalf("body link provenance missing: %+v", result.Candidates)
	}
	got := record.Collection.Documents[0]
	if got.OriginalURL != discoveryURL || got.FinalURL != bodyURL || got.Primary || got.ContentScope != wg.VerifiedExcerptScope ||
		!strings.Contains(got.Text, fact) || !strings.Contains(fullBody, got.Text) || len([]rune(got.Text)) > wg.MaxVerifiedExcerptRunes {
		t.Fatalf("scope or source body mismatch: %+v", got)
	}
	if _, err := e.Ports.Owner.Verify(ctx, env, result.Receipts[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := l1.ValidateStagingItem(ctx, result.Receipts[0].CanonicalID, l1sqlite.L1StagingValidationPolicy{}); err == nil {
		t.Fatal("excerpt entered the generic staging promotion path")
	}
	if _, err := e.Ports.Owner.Verify(ctx, env, result.Receipts[0]); err != nil {
		t.Fatal("blocked promotion changed the run receipt", err)
	}
}

func TestPublicWebSearchNormalizesTypographicApostrophes(t *testing.T) {
	for _, title := range []string{"An Editor’s Notes", "An Editor‘s Notes", "An Editor's Notes"} {
		request := c.Request{Objective: "「" + title + "」で紹介している事例は何？ 出典も教えて。"}
		if got := publicWebSearchQuery(request); got != "An Editor's Notes" {
			t.Fatalf("index query %q from title %q", got, title)
		}
	}
}
