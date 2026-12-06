package main

import (
	"context"
	"encoding/json"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	coreresearch "github.com/Nyukimin/RenCrow_CORE/internal/application/research"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

func TestResearchGoogleCustomSearchRegistration(t *testing.T) {
	const id = "google_custom_search"
	worker := map[string]modulewebgather.SearchProvider{"bing_rss": nil}
	cfg := &config.Config{}
	providers, err := configureResearchSearchProviders(cfg, worker)
	if err != nil || len(providers) != 1 {
		t.Fatalf("default providers: %v, error: %v", providers, err)
	}
	cfg.Research.PermittedProviders = []string{id}
	if _, err := configureResearchSearchProviders(cfg, worker); err == nil {
		t.Fatal("configured Google API without a verified project quota")
	}
	t.Setenv("GOOGLE_API_KEY_CHAT", "test-key")
	t.Setenv("GOOGLE_SEARCH_ENGINE_ID_CHAT", "test-engine")
	if _, err := configureResearchSearchProviders(cfg, worker); err == nil {
		t.Fatal("credentials alone enabled the Google API")
	}
	if _, _, err := configureResearchSources(cfg.Research, nil, true, nil); err == nil {
		t.Fatal("advertised Google API capability without project quota")
	}

	if err := yaml.Unmarshal([]byte("research:\n  permitted_providers: [google_custom_search]\n  google_custom_search_project_daily_limit: 100"), cfg); err != nil {
		t.Fatal(err)
	}
	providers, err = configureResearchSearchProviders(cfg, worker)
	if err != nil || providers[id] == nil || len(worker) != 1 {
		t.Fatalf("eligible Google API missing from isolated Research catalog: %v", err)
	}
}

type googleFixtureDiscovery func(context.Context, engine.DiscoveryRequest) (engine.DiscoveryResult, error)

type googlePublisherFixture struct {
	engine.AcquirePort
	googleFixtureDiscovery
}

func (s googlePublisherFixture) Discover(ctx context.Context, request engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
	return s.googleFixtureDiscovery(ctx, request)
}

type googleResultLinksFixture func(context.Context, string, string, string) ([]string, error)

func (f googleResultLinksFixture) PublisherLinks(ctx context.Context, article, title, prefix string) ([]string, error) {
	return f(ctx, article, title, prefix)
}

func TestGooglePublisherFollowUpPreservesIssuedQuery(t *testing.T) {
	const id = modulewebgather.GoogleCustomSearchProvider
	const objective = "架空著者『" + fixturePublisherBookTitle + "』の文庫版のISBNを、出版社のページで確認して。"
	const query = objective + " 改訂版 佐藤文庫"
	input := engine.DiscoveryRequest{
		Request:  c.Request{Mode: "investigate", SourceKinds: []string{"web"}, Objective: objective, Query: query},
		Provider: c.Capability{ProviderID: id},
		FollowUp: true,
	}
	calls := 0
	routes := &researchSources{sources: map[string]researchSourcePort{id: googlePublisherFixture{
		googleFixtureDiscovery: func(_ context.Context, req engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
			calls++
			if req.Request.Query != query {
				t.Fatalf("issued query lost grounded terms: %q", req.Request.Query)
			}
			return engine.DiscoveryResult{}, nil
		},
	}}}
	if !routes.discoveryEligible(input) {
		t.Fatal("configured Google provider cannot search for a grounded clue")
	}
	_, err := routes.Discover(t.Context(), input)
	if err != nil || calls != 1 {
		t.Fatalf("follow-up discovery calls = %d, err = %v", calls, err)
	}
}

func TestResearchOwnerGoogleResultLinksToVerifiedPublisherWithoutSeed(t *testing.T) {
	ownerCfg, e, tasks := researchOwnerFixture(t)
	const providerID = modulewebgather.GoogleCustomSearchProvider
	const article = "https://ja.wikipedia.org/wiki/Fixture_(novel)"
	const query = "架空著者 " + fixturePublisherBookTitle + " 文庫 ISBN 出版社"
	const objective = "架空著者『" + fixturePublisherBookTitle + "』の文庫版のISBNを、出版社のページで確認して。Googleで検索して、確認に使った出典URLも教えて。"
	if got := googlePublisherSearchQuery(c.Request{Query: query, Objective: objective}, fixturePublisherBookTitle, modulewebgather.ShinchoshaBookLinkPrefix); got != query {
		t.Fatalf("compact search query changed: %q", got)
	}
	cfg := publisherResearchConfig()
	cfg.PermittedProviders[0] = providerID
	cfg.GoogleCustomSearchProjectDailyLimit = 100
	cfg.ProviderRetentionAllowedHosts[providerID] = cfg.ProviderRetentionAllowedHosts[modulewebgather.MediaWikiPublisherLinksProvider]
	policy := configuredResearchSourcePolicy(cfg)
	web := e.Ports.Acquisition.(*coreresearch.Adapters).WithSourcePolicy(policy)
	routes, caps, err := configureResearchSources(cfg, web, true, policy)
	if err != nil {
		t.Fatal(err)
	}
	searchCalls, linkCalls := 0, 0
	routes.web = googlePublisherFixture{
		AcquirePort: publisherTestWeb{acquisition: web, title: "『" + fixturePublisherBookTitle + "』 架空著者 | 新潮社"},
		googleFixtureDiscovery: func(_ context.Context, request engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
			searchCalls++
			if request.Provider.ProviderID != providerID || request.Request.Query != query || len(request.Request.SeedURLs) != 0 {
				t.Fatalf("wrong Google search request: %+v", request)
			}
			return engine.DiscoveryResult{Candidates: []c.Candidate{{
				ProviderID: providerID, SourceKind: "web", URL: article, Rank: 1, QueryRef: modulewebgather.SHA256Text(query),
			}}}, nil
		},
	}
	routes.googleResultLinks = googleResultLinksFixture(func(_ context.Context, parent, title, prefix string) ([]string, error) {
		linkCalls++
		if parent != article || title != fixturePublisherBookTitle || prefix != modulewebgather.ShinchoshaBookLinkPrefix {
			t.Fatalf("wrong publisher discovery input: %q %q %q", parent, title, prefix)
		}
		return []string{"https://www.shinchosha.co.jp/prizes/123456/", fixturePublisherBookURL}, nil
	})
	e.Ports.Capabilities, e.Ports.Discovery, e.Ports.Acquisition = caps, routes, routes
	e.Ports.DiscoveryEligible = routes.discoveryEligible
	w := researchOwnerPost(ownerCfg, e, tasks, map[string]any{
		"operation": "run", "operation_key": "google-publisher-fixture",
		"request": c.Request{
			SchemaVersion: c.RequestSchema, Mode: "collect", Query: objective,
			Objective: objective, Limits: c.Limits{SearchCalls: 1},
		},
	})
	var response researchAdmissionResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); w.Code != 200 || err != nil || response.Result == nil {
		t.Fatalf("HTTP %d result=%s err=%v", w.Code, w.Body.String(), err)
	}
	got := response.Result
	if got.Status != "succeeded" || len(got.SearchPath) != 1 || got.SearchPath[0].ProviderID != providerID ||
		got.SearchPath[0].State != "completed" || len(got.Candidates) != 1 || got.Candidates[0].URL != fixturePublisherBookURL ||
		got.Candidates[0].LinkedFrom != article || got.Counts.DocumentsFetched != 1 || len(got.Receipts) != 1 ||
		searchCalls != 1 || linkCalls != 1 {
		t.Fatalf("missing discovery or publisher evidence: %+v", got)
	}
	record, err := e.Ports.Store.Load(t.Context(), got.RunID)
	if err != nil || len(record.Request.SeedURLs) != 0 || record.Collection == nil ||
		len(record.Collection.Documents) != 1 || record.Collection.Documents[0].FinalURL != fixturePublisherBookURL ||
		!record.Collection.Documents[0].Primary {
		t.Fatalf("canonical source was not stored as primary body evidence: err=%v", err)
	}
}

func TestResearchGoogleISBNUsesDirectResultsFromOtherApprovedPublishers(t *testing.T) {
	const target = "https://publisher.example/works/book"
	cfg := config.ResearchConfig{
		PermittedProviders:                  []string{modulewebgather.GoogleCustomSearchProvider},
		GoogleCustomSearchProjectDailyLimit: 100,
		RetentionAllowedHosts:               []string{"publisher.example"},
		PrimaryHosts:                        []string{"publisher.example"},
	}
	routes := &researchSources{policy: configuredResearchSourcePolicy(cfg)}
	direct := c.Candidate{ProviderID: modulewebgather.GoogleCustomSearchProvider, SourceKind: "web", URL: target, Title: "Actual Google title", Rank: 2}
	candidates, err := routes.googlePublisherCandidates(t.Context(), engine.DiscoveryRequest{}, []c.Candidate{
		{ProviderID: direct.ProviderID, SourceKind: "web", URL: "https://unapproved.example/works/book", Rank: 1},
		direct,
	}, "Requested Work Title", modulewebgather.ShinchoshaBookLinkPrefix)
	if err != nil || len(candidates) != 1 || candidates[0] != direct {
		t.Fatalf("authorized direct result changed or excluded: %+v, err=%v", candidates, err)
	}
}
