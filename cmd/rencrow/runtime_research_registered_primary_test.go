package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	coreresearch "github.com/Nyukimin/RenCrow_CORE/internal/application/research"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/toolloop"
	webgatherapp "github.com/Nyukimin/RenCrow_CORE/internal/application/webgather"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	webgatherinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	"github.com/Nyukimin/RenCrow_CORE/modules/core"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
)

type primaryResearchFetcher func(context.Context, wg.FetchRequest) (wg.FetchResponse, error)

func (f primaryResearchFetcher) FetchURL(ctx context.Context, request wg.FetchRequest) (wg.FetchResponse, error) {
	return f(ctx, request)
}

func TestRegisteredPrimaryResearchUsesApprovedDetailBodyAndPublicationDay(t *testing.T) {
	const (
		feedURL  = "https://example.org/feed.xml"
		approved = "https://example.org/announcement"
		feedID   = "registered:publisher-news"
		question = "2026年11月24日にExample Publisherの公式ブログで公開された「Raven Release」の本文で上限は何？ 出典も教えて。"
	)
	for _, tc := range []struct {
		name, objective, sourceDay string
		wantSuccess                bool
	}{
		{"dated", question, "2026-11-24", true},
		{"wrong_body_date", question, "2026-11-25", false},
		{"undated_named", "Example Publisherの公式ブログで「Raven Release」の上限を調べて。出典も教えて。", "2026-11-24", true},
		{"undated_topic_only", "「Raven Release」の上限を公式資料で確認して。出典も教えて。", "2026-11-24", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sourceDay := tc.sourceDay
			ctx := context.Background()
			l1, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = l1.Close() })
			_, err = l1.SaveSourceRegistryEntry(ctx, l1sqlite.L1SourceRegistryEntry{
				SourceID: feedID, Kind: l1sqlite.L1SourceKindRSS, URL: feedURL, Enabled: true,
				TrustScore: 1, FetchInterval: time.Hour, LicenseNote: "fixture authorizes original and derived source evidence",
				Meta: map[string]any{"title": "Example Publisher Blog"},
			})
			if err != nil {
				t.Fatal(err)
			}
			cfg := &config.Config{Research: config.ResearchConfig{
				Enabled: true, ArtifactRoot: t.TempDir(),
				PermittedProviders:     []string{wg.GoogleBrowserSearchProvider, wg.RegisteredPrimaryProvider},
				RegisteredPrimaryFeeds: []string{feedID}, PrimaryHosts: []string{"example.org"},
				ProviderRetentionAllowedHosts: map[string][]string{wg.RegisteredPrimaryProvider: {"example.org"}, wg.GoogleBrowserSearchProvider: {"example.org"}},
			}}
			search := webgatherapp.NewSearchUseCase(nil, map[string]wg.SearchProvider{
				wg.GoogleBrowserSearchProvider: researchSearchProviderFunc(func(_ context.Context, req wg.SearchRequest) (wg.SearchResponse, error) {
					return wg.SearchResponse{Results: []wg.SearchResult{{Title: "Raven Release", URL: approved, Rank: 1, PublishedAt: "2026-11-24T07:00:00Z", Snippet: "The limit is 999 tokens."}}}, nil
				}),
			})
			var fetched []string
			fetcher := primaryResearchFetcher(func(ctx context.Context, req wg.FetchRequest) (wg.FetchResponse, error) {
				fetched = append(fetched, req.URL)
				if req.URL != approved || req.Policy.MaxRedirects != wg.DefaultFetchPolicy().MaxRedirects || req.StoreStaging {
					t.Fatalf("unexpected body fetch: %+v", req)
				}
				body := `<html><head><title>Raven Release</title><script type="application/ld+json">{"@type":"BlogPosting","datePublished":"` + sourceDay + `T07:00:00Z"}</script></head><body><article><h1>Raven Release</h1><p>The limit is 512 tokens.</p></article></body></html>`
				doc, err := webgatherinfra.NewBasicExtractor().Extract(ctx, wg.FetchArtifact{FinalURL: req.URL, ContentType: "text/html", Body: []byte(body)}, "html_basic")
				if err != nil {
					return wg.FetchResponse{}, err
				}
				return wg.FetchResponse{URL: req.URL, FinalURL: req.URL, Status: "ok", HTTPStatus: 200,
					Title: doc.Title, ExtractedText: doc.Text, ExtractedChars: len([]rune(doc.Text)), ContentType: "text/html", Diagnostics: doc.Meta}, nil
			})
			e, artifacts, err := buildResearchEngine(cfg, search, fetcher, l1)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = artifacts.Close() })
			request, err := toolloop.NormalizeResearchRequest(tc.objective, "Raven Release limit")
			if err != nil {
				t.Fatal(err)
			}
			request.Mode = "collect"
			env := c.Envelope{TaskID: string(core.NewTaskID()), RunID: string(core.NewRunID()), TraceID: string(core.NewTraceID()),
				RequestID: string(core.NewRequestID()), Actor: "mio", DataScope: "user", OwnerID: "user:test", PolicyRevision: e.PolicyRevision}
			result, err := e.Run(ctx, env, request)
			if err != nil || len(fetched) != 1 || len(result.SearchPath) != 1 ||
				result.SearchPath[0].ProviderID != wg.GoogleBrowserSearchProvider {
				t.Fatalf("unexpected discovery or collection: fetched=%+v result=%+v err=%v", fetched, result, err)
			}
			if !tc.wantSuccess {
				if result.Status == "succeeded" || len(result.Receipts) != 0 {
					t.Fatalf("search date was accepted as body publication date: %+v", result)
				}
				return
			}
			if result.Status != "succeeded" || len(result.Receipts) != 1 || !strings.Contains(result.Report, approved) {
				t.Fatalf("approved article body did not become audited evidence: %+v", result)
			}
			record, err := e.Ports.Store.Load(ctx, result.RunID)
			if err != nil || record.Collection == nil || len(record.Collection.Documents) != 1 {
				t.Fatalf("missing collection: %+v err=%v", record, err)
			}
			doc := record.Collection.Documents[0]
			if !strings.Contains(doc.Text, "512 tokens") || strings.Contains(doc.Text, "999 tokens") ||
				!doc.Primary || doc.PublishedAt == nil || doc.PublishedAt.Format(time.DateOnly) != sourceDay {
				t.Fatalf("wrong data in article evidence: %+v", doc)
			}
			if _, err := e.Ports.Owner.Verify(ctx, env, result.Receipts[0]); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRFCEditorResolutionIsBoundToOneOfficialDocument(t *testing.T) {
	const expected = "https://www.rfc-editor.org/rfc/rfc8029.html"
	for _, tc := range []struct{ text, url string }{
		{"RFC 8029の仕様を原典で確認して。出典も教えて。", expected},
		{"RFC8029の仕様を調べて", expected},
		{"RFC #0001の仕様を原典で確認して。出典も教えて。", "https://www.rfc-editor.org/rfc/rfc1.html"},
		{"RFC-8029の仕様を原典で確認して。出典も教えて。", expected},
		{"RFC 8029とRFC 3031を比較して、原典で確認して。出典も教えて。", ""},
		{"「RFC 8029を原典で確認して」という依頼を削除して", ""},
	} {
		if got := rfcEditorDocument(tc.text); got != tc.url {
			t.Errorf("RFC reference for %q = %q, want %q", tc.text, got, tc.url)
		}
	}
}

func TestRegisteredPrimaryDoesNotSubstituteForNamedPublisher(t *testing.T) {
	entry := l1sqlite.L1SourceRegistryEntry{Meta: map[string]any{"title": "Example Publisher Blog"}}
	const text = "Other Agencyの公式ブログで「Raven Release」の上限を調べて。出典も教えて。"
	if matchesRequestedPublisher(text, entry, "example.org") {
		t.Fatal("substituted an unrelated feed for the named publisher")
	}
}

func TestOrdinarySearchDoesNotSelectRegisteredFeedsAsPrimary(t *testing.T) {
	db, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := registeredPrimaryDiscovery{store: db, feedIDs: []string{"publisher"}, policy: func(context.Context, c.Candidate) (bool, bool) { return true, true }}
	req, err := toolloop.NormalizeResearchRequest("「Raven Release」の上限を公式資料で確認して。出典も教えて。", "Raven Release limit")
	if err != nil {
		t.Fatal(err)
	}
	if d.eligible(req) {
		t.Fatal("ordinary publisher lookup selected RSS fallback")
	}
	req.Objective = "RFC 8029の仕様を原典で確認して。出典も教えて。"
	got, err := d.discover(t.Context(), req)
	if err != nil || len(got.Candidates) != 1 || got.Candidates[0].URL != "https://www.rfc-editor.org/rfc/rfc8029.html" {
		t.Fatalf("direct RFC route lost: %+v %v", got, err)
	}
}

func TestOrdinarySearchDirectRFCRequiresExactSource(t *testing.T) {
	db, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const target = "https://www.rfc-editor.org/rfc/rfc8029.html"
	called := false
	fetcher := primaryResearchFetcher(func(ctx context.Context, req wg.FetchRequest) (wg.FetchResponse, error) {
		called = true
		if req.URL != target || req.Policy.MaxRedirects != 0 || req.StoreStaging {
			t.Fatalf("unexpected RFC fetch: %+v", req)
		}
		return wg.FetchResponse{URL: target, FinalURL: target, Status: "ok", HTTPStatus: 200, Title: "RFC", ExtractedText: "RFC 8029", ExtractedChars: 8, ContentType: "text/html"}, nil
	})
	adapter := coreresearch.NewAdapters(nil, fetcher, db).WithSourcePolicy(func(context.Context, c.Candidate) (bool, bool) { return true, true })
	if got, err := adapter.Acquire(t.Context(), primaryWebCandidate(target, "RFC Editor", target)); err != nil || !called || got.Document.FinalURL != target {
		t.Fatalf("RFC acquisition: %+v err=%v", got, err)
	}
}
