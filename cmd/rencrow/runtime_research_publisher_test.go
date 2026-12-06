package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	coreresearch "github.com/Nyukimin/RenCrow_CORE/internal/application/research"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

const fixturePublisherBookURL = "https://www.shinchosha.co.jp/book/123456/"
const fixturePublisherBookTitle = "架空文庫"

type publisherLinkFinderFunc func(context.Context, string, string) ([]string, error)

func (f publisherLinkFinderFunc) ExternalLinksByTitle(ctx context.Context, title, prefix string) ([]string, error) {
	return f(ctx, title, prefix)
}

type publisherTestWeb struct {
	acquisition engine.AcquirePort
	title       string
}

func (w publisherTestWeb) Discover(context.Context, engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
	return engine.DiscoveryResult{Code: "search_failed", Browser: &c.BrowserSearchObservation{HTTPStatus: 429}}, nil
}
func (w publisherTestWeb) Acquire(ctx context.Context, candidate c.Candidate) (engine.AcquireResult, error) {
	result, err := w.acquisition.Acquire(ctx, candidate)
	result.Document.Title = w.title
	return result, err
}

func publisherResearchConfig() config.ResearchConfig {
	return config.ResearchConfig{
		PermittedProviders: []string{wg.GoogleBrowserSearchProvider, wg.MediaWikiPublisherLinksProvider, "mediawiki"},
		MediaWikiSite:      "ja",
		ProviderRetentionAllowedHosts: map[string][]string{
			wg.MediaWikiPublisherLinksProvider: {"www.shinchosha.co.jp"},
		},
		PrimaryHosts: []string{"www.shinchosha.co.jp"},
	}
}

func TestResearchPublisherDiscoveryUsesAuthorizedSourceAfterSearchFailure(t *testing.T) {
	ownerCfg, e, tasks := researchOwnerFixture(t)
	cfg := publisherResearchConfig()
	policy := configuredResearchSourcePolicy(cfg)
	web := e.Ports.Acquisition.(*coreresearch.Adapters).WithSourcePolicy(policy)
	routes, caps, err := configureResearchSources(cfg, web, true, policy)
	if err != nil {
		t.Fatal(err)
	}
	routes.web = publisherTestWeb{acquisition: web, title: "『" + fixturePublisherBookTitle + "』 架空著者 | 新潮社"}
	searches := 0
	routes.publisherLinks = publisherLinkFinderFunc(func(_ context.Context, title, prefix string) ([]string, error) {
		searches++
		if title != fixturePublisherBookTitle || prefix != wg.ShinchoshaBookLinkPrefix {
			t.Fatalf("publisher search leaked unrelated query: title=%q prefix=%q", title, prefix)
		}
		return []string{
			"https://other.example/book/123456/",
			"https://www.shinchosha.co.jp/book/123456/?redirect=1",
			"https://www.shinchosha.co.jp/prizes/123456/",
			fixturePublisherBookURL, fixturePublisherBookURL,
		}, nil
	})
	e.Ports.Capabilities, e.Ports.Discovery, e.Ports.Acquisition = caps, routes, routes
	e.Ports.DiscoveryEligible = routes.discoveryEligible
	for _, tc := range []struct {
		name, objective, status string
		attempts                int
	}{
		{"unrelated", "映画『架空映像』の評判を確認して", "failed", 1},
		{"book", "架空著者『" + fixturePublisherBookTitle + "』の文庫版ISBNを出版社のページで確認して", "succeeded", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := researchOwnerPost(ownerCfg, e, tasks, map[string]any{
				"operation": "run", "operation_key": "publisher-fixture-" + tc.name,
				"request": c.Request{
					SchemaVersion: c.RequestSchema, Mode: "collect", Objective: tc.objective, Query: "調査",
					Limits: c.Limits{SearchCalls: 2},
				},
			})
			var response researchAdmissionResponse
			if err := json.Unmarshal(w.Body.Bytes(), &response); w.Code != 200 || err != nil || response.Result == nil {
				t.Fatalf("HTTP %d result=%s err=%v", w.Code, w.Body.String(), err)
			}
			result := response.Result
			if result.Status != tc.status || len(result.SearchPath) != tc.attempts || result.SearchPath[0].Browser == nil || result.SearchPath[0].Browser.HTTPStatus != 429 {
				t.Fatalf("unexpected search outcome: %+v", result)
			}
			if tc.attempts == 1 {
				if searches != 0 || result.SearchTermination != "no_eligible_retry" {
					t.Fatalf("unrelated search applied book discovery: %+v", result)
				}
				return
			}
			if searches != 1 || result.SearchPath[1].ProviderID != wg.MediaWikiPublisherLinksProvider ||
				result.SearchPath[1].State != "completed" || len(result.Candidates) != 1 ||
				result.Candidates[0].URL != fixturePublisherBookURL || result.Counts.DocumentsFetched != 1 {
				t.Fatalf("authorized publisher route did not supply evidence: %+v", result)
			}
		})
	}
	good := c.Candidate{ProviderID: wg.MediaWikiPublisherLinksProvider, SourceKind: "web", URL: fixturePublisherBookURL, StableID: fixturePublisherBookURL, Title: "別作品"}
	got, err := routes.Acquire(context.Background(), good)
	if err != nil || got.Code != "document_identity_mismatch" {
		t.Fatalf("wrong work accepted: %+v %v", got, err)
	}
}

func TestResearchPublisherDiscoveryRequiresExplicitPermissions(t *testing.T) {
	for _, revoke := range []func(*config.ResearchConfig){
		func(cfg *config.ResearchConfig) { cfg.PrimaryHosts = nil },
		func(cfg *config.ResearchConfig) { cfg.ProviderRetentionAllowedHosts = nil },
		func(cfg *config.ResearchConfig) { cfg.PermittedProviders = cfg.PermittedProviders[:2] },
	} {
		cfg := publisherResearchConfig()
		revoke(&cfg)
		if _, _, err := configureResearchSources(cfg, nil, true, configuredResearchSourcePolicy(cfg)); err == nil {
			t.Fatalf("publisher route accepted incomplete permission: %+v", cfg)
		}
	}
}
