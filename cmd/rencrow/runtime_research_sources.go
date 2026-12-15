package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	coreresearch "github.com/Nyukimin/RenCrow_CORE/internal/application/research"
	webgatherapp "github.com/Nyukimin/RenCrow_CORE/internal/application/webgather"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	browseractorinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/browseractor"
	webgatherinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/provider"
)

type researchSourcePort interface {
	engine.DiscoverPort
	engine.AcquirePort
}

func configuredResearchSourcePolicy(cfg config.ResearchConfig) coreresearch.SourcePolicy {
	allowed := func(hosts []string, raw string) bool {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return false
		}
		for _, host := range hosts {
			if strings.EqualFold(host, u.Hostname()) {
				return true
			}
		}
		return false
	}
	return func(_ context.Context, candidate c.Candidate) (bool, bool) {
		if candidate.ProviderID == modulewebgather.PublicWebSearchProvider {
			return slices.Contains(cfg.PermittedProviders, candidate.ProviderID) && candidate.SourceKind == "web" && modulewebgather.PublicExcerptURL(candidate.URL) == candidate.URL, false
		}
		if candidate.ProviderID == modulewebgather.MediaWikiPublisherLinksProvider {
			authorized := slices.Contains(cfg.PermittedProviders, candidate.ProviderID) &&
				modulewebgather.IsPublisherWorkURL(candidate.URL) &&
				allowed(cfg.ProviderRetentionAllowedHosts[candidate.ProviderID], candidate.URL) &&
				allowed(cfg.PrimaryHosts, candidate.URL)
			return authorized, authorized
		}
		if candidate.ProviderID == modulewebgather.MovieCreditCatalogProvider {
			for _, index := range cfg.MovieCreditCatalogs {
				if slices.Contains(cfg.PermittedProviders, candidate.ProviderID) &&
					movieCreditCatalogContains(index, candidate.URL) &&
					allowed(cfg.ProviderRetentionAllowedHosts[candidate.ProviderID], candidate.URL) &&
					allowed(cfg.PrimaryHosts, candidate.URL) {
					return true, true
				}
			}
			return false, false
		}
		retained := allowed(cfg.RetentionAllowedHosts, candidate.URL) || allowed(cfg.ProviderRetentionAllowedHosts[candidate.ProviderID], candidate.URL)
		if candidate.ProviderID == modulewebgather.GoogleCustomSearchProvider {
			authorized := slices.Contains(cfg.PermittedProviders, candidate.ProviderID) && validateGoogleCustomSearchProjectLimit(cfg) == nil
			return authorized && retained, authorized && allowed(cfg.PrimaryHosts, candidate.URL)
		}
		if candidate.ProviderID == modulewebgather.RegisteredPrimaryProvider {
			authorized := slices.Contains(cfg.PermittedProviders, candidate.ProviderID) && retained && allowed(cfg.PrimaryHosts, candidate.URL)
			return authorized, authorized
		}
		return retained, allowed(cfg.PrimaryHosts, candidate.URL)
	}
}

// This composition adapter selects only administrator-enabled implementations;
// Tool metadata and provider eligibility remain owned by CORE and the Engine.
type researchSources struct {
	web                       researchSourcePort
	sources                   map[string]researchSourcePort
	policy                    coreresearch.SourcePolicy
	publisherLinks            researchPublisherLinkFinder
	googleResultLinks         researchGoogleResultLinks
	googleCustomSearchEnabled bool
	googleBrowserEnabled      bool
	searxng                   c.Capability
	publisherPrefixes         map[string]bool
	movieCreditCatalogs       map[string]string
	registeredPrimary         *registeredPrimaryDiscovery
	publicWeb                 *publicWebDiscovery
}

func (s *researchSources) discoveryEligible(input engine.DiscoveryRequest) bool {
	if modulewebgather.IsFeedProvider(input.Provider.ProviderID) {
		return false
	}
	if s.googleBrowserEnabled && input.Request.Provider == "" {
		switch input.Provider.ProviderID {
		case "searxng", "yacy", "local_cache":
			// Google owns the ordinary web slot. Explicit requests keep
			// their configured provider and specialized routes stay eligible.
			return false
		}
	}
	if input.FollowUp {
		switch input.Provider.ProviderID {
		case modulewebgather.GoogleBrowserSearchProvider, modulewebgather.GoogleCustomSearchProvider, modulewebgather.PublicWebSearchProvider, "searxng", "yacy", "local_cache":
		default:
			return false
		}
	}
	if input.Provider.ProviderID == modulewebgather.PublicWebSearchProvider {
		return s.publicWeb != nil && publicWebResearchEligible(input.Request)
	}
	if input.Provider.ProviderID == modulewebgather.RegisteredPrimaryProvider {
		return s.registeredPrimary != nil && s.registeredPrimary.eligible(input.Request)
	}
	if input.Provider.ProviderID == provider.MediaWikiID && slices.Equal(input.Request.SourceKinds, []string{"web"}) && input.Request.Provider == "" {
		return input.Request.TimeWindow == nil && !input.Request.Outputs.Evidence.RequirePrimary && routing.AllowsSecondaryResearchSource(input.Request.Objective)
	}
	if input.Provider.ProviderID == modulewebgather.MovieCreditCatalogProvider {
		return s.web != nil && movieCreditSource(s.movieCreditCatalogs, input.Request.Objective) != ""
	}
	if input.Provider.ProviderID != modulewebgather.MediaWikiPublisherLinksProvider {
		return true
	}
	title, prefix := researchPublisherWork(input.Request)
	return s.publisherLinks != nil && title != "" && s.publisherPrefixes[prefix]
}

func (s *researchSources) Discover(ctx context.Context, req engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
	if id := req.Provider.ProviderID; modulewebgather.IsFeedProvider(id) && !(id == "rss_atom" && engine.FreshAcquisition(ctx)) {
		return engine.DiscoveryResult{Code: "blocked_by_policy"}, nil
	}
	if req.Provider.ProviderID == modulewebgather.PublicWebSearchProvider {
		if s.publicWeb == nil {
			return engine.DiscoveryResult{Code: "unavailable"}, nil
		}
		if req.FollowUp {
			return s.publicWeb.discoverQuery(ctx, req.Request, req.Request.Query)
		}
		return s.publicWeb.discover(ctx, req.Request)
	}
	if req.Provider.ProviderID == modulewebgather.MediaWikiPublisherLinksProvider {
		return s.discoverPublisherWorks(ctx, req)
	}
	if req.Provider.ProviderID == modulewebgather.MovieCreditCatalogProvider {
		return s.discoverMovieCredits(ctx, req)
	}
	if req.Provider.ProviderID == modulewebgather.RegisteredPrimaryProvider {
		return s.registeredPrimary.discover(ctx, req.Request)
	}
	source, ok := s.sources[req.Provider.ProviderID]
	if !ok {
		source = s.web
	}
	wikiWeb := req.Provider.ProviderID == provider.MediaWikiID && slices.Equal(req.Request.SourceKinds, []string{"web"})
	if wikiWeb {
		req.Request.Query = researchMediaWikiQuery(req.Request.Objective, req.Request.Query)
		req.Request.Limits.Candidates = min(3, req.Request.Limits.Candidates)
	}
	officialGoogle := req.Provider.ProviderID == modulewebgather.GoogleCustomSearchProvider
	if officialGoogle && (webgatherapp.ContainsCredentialLikeText(req.Request.Objective) || webgatherapp.ContainsCredentialLikeText(req.Request.Query)) {
		return engine.DiscoveryResult{Code: "blocked_by_policy"}, nil
	}
	var title, prefix string
	if officialGoogle && req.Request.Mode != "search_only" {
		title, prefix = researchPublisherWork(req.Request)
		if title != "" && !req.FollowUp {
			req.Request.Query = googlePublisherSearchQuery(req.Request, title, prefix)
		}
	}
	var result engine.DiscoveryResult
	var err error
	if req.Provider.ProviderID == modulewebgather.GoogleBrowserSearchProvider && s.googleBrowserEnabled {
		result, err = s.discoverGoogleOrSearXNG(ctx, source, req)
	} else {
		result, err = source.Discover(ctx, req)
	}
	if officialGoogle && err == nil && result.Code == "" && title != "" {
		result.Candidates, err = s.googlePublisherCandidates(ctx, req, result.Candidates, title, prefix)
		if err != nil {
			result.Code = "publisher_links_failed"
			return result, err
		}
	}
	googleSearch := officialGoogle || req.Provider.ProviderID == modulewebgather.GoogleBrowserSearchProvider
	if googleSearch && s.registeredPrimary != nil {
		if target := rfcEditorDocument(req.Request.Objective); target != "" {
			result.Candidates = slices.DeleteFunc(result.Candidates, func(candidate c.Candidate) bool {
				return candidate.URL != target
			})
		} else if len(result.Candidates) > 0 && routing.ExplicitNamedPublisherFeed(req.Request.Objective) {
			feeds, feedErr := s.registeredPrimary.matchingFeeds(ctx, req.Request.Objective)
			if feedErr != nil {
				result.Candidates = nil
				result.Code = "registry_unavailable"
				return result, feedErr
			}
			result.Candidates = slices.DeleteFunc(result.Candidates, func(candidate c.Candidate) bool {
				target := primaryRegisteredURL(candidate.URL)
				return target == nil || !slices.ContainsFunc(feeds, func(feed *url.URL) bool { return feed.Host == target.Host })
			})
		}
	}
	if wikiWeb {
		if title := researchQuotedWorkTitle(req.Request.Objective); title != "" {
			result.Candidates = slices.DeleteFunc(result.Candidates, func(candidate c.Candidate) bool {
				base, _, _ := strings.Cut(candidate.Title, " (")
				return !strings.EqualFold(candidate.Title, title) && !strings.EqualFold(base, title)
			})
			// The first identity match is enough to begin body verification.
			result.Candidates = result.Candidates[:min(1, len(result.Candidates))]
		}
		for i := range result.Candidates {
			result.Candidates[i].SourceKind = "web"
		}
	}
	if googleSearch && req.Request.Mode != "search_only" && s.policy != nil && routing.AllowsSecondaryResearchSource(req.Request.Objective) {
		// An unauthorized URL cannot yield body evidence. Keep the fetch
		// budget available for results the owner can retain or a bounded retry.
		result.Candidates = slices.DeleteFunc(result.Candidates, func(candidate c.Candidate) bool {
			retained, _ := s.policy(ctx, candidate)
			return !retained
		})
	}
	if routing.ExplicitEigaWorkPageVerification(req.Request.Objective) {
		result.Candidates = slices.DeleteFunc(result.Candidates, func(candidate c.Candidate) bool {
			if !modulewebgather.IsEigaMovieURL(candidate.URL) || s.policy == nil {
				return true
			}
			retained, primary := s.policy(ctx, candidate)
			return !retained || !primary
		})
	}
	return result, err
}

func (s *researchSources) discoverGoogleOrSearXNG(ctx context.Context, source researchSourcePort, req engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
	const google = modulewebgather.GoogleBrowserSearchProvider
	var priorRest *c.BrowserSearchObservation
	var searxngUnavailable bool
	for _, attempt := range req.PriorAttempts {
		if attempt.RequestedProviderID == google && attempt.FallbackReason == "google_resting" {
			priorRest = attempt.Browser
			searxngUnavailable = searxngUnavailable || attempt.Code == "searxng_unavailable"
		}
	}
	req.CacheOnly = priorRest != nil
	result, err := source.Discover(ctx, req)
	browser := result.Browser
	if ctx.Err() != nil || browser == nil || (browser.PageState != "cooldown" && browser.ErrorCode != "google_rest_today") {
		return result, err
	}
	if priorRest != nil && browser.RestObservedAt == nil {
		browser = priorRest
	}
	if !s.searxng.Ready || searxngUnavailable {
		return engine.DiscoveryResult{
			ProviderID: "searxng", FallbackReason: "google_resting", Code: "searxng_unavailable", Browser: browser,
		}, nil
	}
	req.Provider = s.searxng
	req.CacheOnly = false
	result, err = source.Discover(ctx, req)
	result.ProviderID, result.FallbackReason, result.Browser = "searxng", "google_resting", browser
	if err != nil {
		result.Code = "searxng_unavailable"
	}
	return result, err
}

func researchMediaWikiQuery(objective, query string) string {
	title := researchQuotedWorkTitle(objective)
	if title == "" || strings.ContainsAny(title, "\r\n:\"\\") {
		return query
	}
	// CirrusSearch requires prefix: to be last. Apply contextual words as
	// a search term while keeping the title as the page-identity constraint.
	titleQuery := "prefix:" + title
	prefix := strings.TrimSpace(objective[:quotedWorkTitle.FindStringIndex(objective)[0]])
	if prefix != "" && utf8.RuneCountInString(prefix) <= 12 && !strings.ContainsAny(prefix, " 、。！？?:\"\\") {
		return prefix + " " + titleQuery
	}
	return titleQuery
}

func (s *researchSources) AcquireForRequest(ctx context.Context, input engine.AcquisitionRequest) (engine.AcquireResult, error) {
	if input.Candidate.ProviderID == modulewebgather.PublicWebSearchProvider && s.publicWeb != nil {
		return s.publicWeb.acquire(ctx, input)
	}
	return s.acquire(ctx, input)
}

func (s *researchSources) Acquire(ctx context.Context, candidate c.Candidate) (engine.AcquireResult, error) {
	return s.acquire(ctx, engine.AcquisitionRequest{Candidate: candidate})
}

func (s *researchSources) acquire(ctx context.Context, input engine.AcquisitionRequest) (engine.AcquireResult, error) {
	candidate := input.Candidate
	if candidate.ProviderID == modulewebgather.PublicWebSearchProvider {
		return engine.AcquireResult{Code: "blocked_by_policy"}, nil
	}
	if candidate.ProviderID == modulewebgather.GoogleCustomSearchProvider && !s.googleCustomSearchEnabled {
		return engine.AcquireResult{Code: "unavailable"}, nil
	}
	linkedGoogle := candidate.ProviderID == modulewebgather.GoogleCustomSearchProvider && candidate.LinkedFrom != ""
	publisherWork := candidate.ProviderID == modulewebgather.MediaWikiPublisherLinksProvider || linkedGoogle
	if publisherWork && (s.publisherLinks == nil || !modulewebgather.IsPublisherWorkURL(candidate.URL)) {
		return engine.AcquireResult{Code: "blocked_by_policy"}, nil
	}
	source, configured := s.sources[candidate.ProviderID]
	if !configured {
		switch candidate.ProviderID {
		case provider.MediaWikiID, provider.PyPIID, provider.GitHubID, provider.HuggingFaceID, provider.ArxivID:
			return engine.AcquireResult{Code: "unavailable"}, fmt.Errorf("requested source is not configured")
		}
		source = s.web
	}
	if source == nil || s.policy == nil {
		return engine.AcquireResult{Code: "unavailable"}, fmt.Errorf("Research acquisition or retention policy is unavailable")
	}
	retained, primary := s.policy(ctx, candidate)
	if !retained || ((publisherWork || candidate.ProviderID == modulewebgather.RegisteredPrimaryProvider) && !primary) {
		return engine.AcquireResult{Code: "blocked_by_policy"}, nil
	}
	if candidate.ProviderID == modulewebgather.RegisteredPrimaryProvider {
		authorized, err := s.registeredPrimary.authorizedCandidate(ctx, candidate)
		if err != nil {
			return engine.AcquireResult{Code: "registry_unavailable"}, err
		}
		if !authorized {
			return engine.AcquireResult{Code: "blocked_by_policy"}, nil
		}
	}
	wikiWeb := candidate.ProviderID == provider.MediaWikiID && candidate.SourceKind == "web"
	sourceCandidate := candidate
	if wikiWeb {
		sourceCandidate.SourceKind = provider.MediaWikiID
	}
	var result engine.AcquireResult
	var err error
	if scoped, ok := source.(engine.RequestAcquirer); ok {
		input.Candidate = sourceCandidate
		result, err = scoped.AcquireForRequest(ctx, input)
	} else {
		result, err = source.Acquire(ctx, sourceCandidate)
	}
	if err != nil || result.Code != "" {
		return result, err
	}
	if wikiWeb {
		result.Document.SourceKind = candidate.SourceKind
		// The report cites FinalURL. Give it the very revision whose body
		// was verified by the provider, while preserving the article URL.
		result.Document.FinalURL = result.Document.SourceRef
	}
	if candidate.ProviderID == modulewebgather.RegisteredPrimaryProvider && candidate.QueryRef != candidate.URL {
		feedTitle := strings.Join(primaryResearchWords(candidate.Title), "")
		pageTitle := strings.Join(primaryResearchWords(result.Document.Title), "")
		if feedTitle == "" || !strings.Contains(pageTitle, feedTitle) {
			return engine.AcquireResult{Code: "document_identity_mismatch"}, nil
		}
	}
	if candidate.ProviderID == modulewebgather.MovieCreditCatalogProvider && !movieCreditDocumentMatches(candidate, result.Document) {
		return engine.AcquireResult{Code: "document_identity_mismatch"}, nil
	}
	if publisherWork && !researchPublisherTitleMatches(candidate, result.Document.Title) {
		return engine.AcquireResult{Code: "document_identity_mismatch"}, nil
	}
	for _, raw := range []string{result.Document.OriginalURL, result.Document.FinalURL} {
		if publisherWork && raw != candidate.URL {
			return engine.AcquireResult{Code: "blocked_by_policy"}, nil
		}
		checked := candidate
		checked.URL = raw
		allowed, isPrimary := s.policy(ctx, checked)
		retained, primary = retained && allowed, primary && isPrimary
	}
	if !retained {
		return engine.AcquireResult{Code: "blocked_by_policy"}, nil
	}
	result.Document.Primary = result.Document.Primary && primary
	return result, nil
}

func configureResearchSources(cfg config.ResearchConfig, web *coreresearch.Adapters, directFetchReady bool, policy coreresearch.SourcePolicy) (*researchSources, []c.Capability, error) {
	routes := &researchSources{web: web, sources: map[string]researchSourcePort{}, policy: policy}
	caps := []c.Capability{}
	if directFetchReady {
		// The ordinary HTTP fetch route is acquisition-only. Its configured
		// capability supports explicit URL collection and registered web
		// refreshes, but never claims a search provider.
		caps = append(caps, c.Capability{ProviderID: "direct", SourceKinds: []string{"web"}, Search: false, FetchText: true, Enabled: true, Ready: true, FreeAllowed: true})
	}
	seen := map[string]bool{}
	for id := range cfg.ProviderRetentionAllowedHosts {
		switch id {
		case "direct", "google_browser_manual", modulewebgather.GoogleBrowserSearchProvider, modulewebgather.GoogleCustomSearchProvider, modulewebgather.MediaWikiPublisherLinksProvider, modulewebgather.MovieCreditCatalogProvider, modulewebgather.RegisteredPrimaryProvider, "bing_rss", "bing_news_rss", "rss_atom", "sitemap", "searxng", "yacy", "local_cache", provider.MediaWikiID, provider.PyPIID, provider.GitHubID, provider.HuggingFaceID, provider.ArxivID:
		default:
			return nil, nil, fmt.Errorf("Research retention host policy has an unknown provider %q", id)
		}
	}
	for id, licenses := range cfg.ProviderAllowedLicenses {
		switch id {
		case provider.GitHubID, provider.HuggingFaceID, provider.ArxivID:
		default:
			return nil, nil, fmt.Errorf("Research retention policy has an unknown provider %q", id)
		}
		for _, license := range licenses {
			if license == "" || strings.TrimSpace(license) != license {
				return nil, nil, fmt.Errorf("Research provider %q has a noncanonical license entry", id)
			}
		}
	}
	for _, id := range cfg.PermittedProviders {
		if seen[id] {
			return nil, nil, fmt.Errorf("duplicate Research provider %q", id)
		}
		seen[id] = true
		kinds := []string{"web"}
		fetchText := true
		switch id {
		case modulewebgather.GoogleCustomSearchProvider:
			if err := validateGoogleCustomSearchProjectLimit(cfg); err != nil {
				return nil, nil, err
			}
			routes.googleCustomSearchEnabled = true
			if links := webgatherinfra.NewMediaWikiResultLinks(cfg.MediaWikiSite); links != nil {
				routes.googleResultLinks = links
			}
			fetchText = directFetchReady
		case modulewebgather.GoogleBrowserSearchProvider:
			if !cfg.GoogleBrowserEnabled() {
				continue
			}
			routes.googleBrowserEnabled = true
			fetchText = directFetchReady
		case modulewebgather.PublicWebSearchProvider:
			fetchText = directFetchReady
		case modulewebgather.RegisteredPrimaryProvider:
			fetchText = directFetchReady
			ids := make(map[string]bool)
			for _, id := range cfg.RegisteredPrimaryFeeds {
				if id == "" || strings.TrimSpace(id) != id || ids[id] {
					return nil, nil, fmt.Errorf("Research %q requires canonical unique feed IDs", modulewebgather.RegisteredPrimaryProvider)
				}
				ids[id] = true
			}
		case modulewebgather.MediaWikiPublisherLinksProvider:
			routes.publisherPrefixes = make(map[string]bool)
			for _, prefix := range []string{modulewebgather.ShinchoshaBookLinkPrefix, modulewebgather.EigaMovieLinkPrefix} {
				host, _, _ := strings.Cut(prefix, "/")
				if slices.Contains(cfg.ProviderRetentionAllowedHosts[id], host) && slices.Contains(cfg.PrimaryHosts, host) {
					routes.publisherPrefixes[prefix] = true
				}
			}
			if !slices.Contains(cfg.PermittedProviders, provider.MediaWikiID) || len(routes.publisherPrefixes) == 0 {
				return nil, nil, fmt.Errorf("Research provider %q requires MediaWiki and configured retention and primary host allowlists for a supported work source", id)
			}
			source, err := provider.NewMediaWiki(cfg.MediaWikiSite, provider.Policy{}, nil)
			if err != nil {
				return nil, nil, err
			}
			routes.publisherLinks = source
			fetchText = directFetchReady
		case modulewebgather.MovieCreditCatalogProvider:
			if len(cfg.MovieCreditCatalogs) == 0 || policy == nil {
				return nil, nil, fmt.Errorf("Research %q requires an explicitly registered official movie catalog", id)
			}
			for name, index := range cfg.MovieCreditCatalogs {
				retained, primary := policy(context.Background(), c.Candidate{ProviderID: id, SourceKind: "web", URL: index})
				if name == "" || strings.TrimSpace(name) != name || !retained || !primary {
					return nil, nil, fmt.Errorf("Research %q requires a named HTTPS movie catalog whose host is listed in the configured primary and provider retention host allowlists", id)
				}
			}
			routes.movieCreditCatalogs = cfg.MovieCreditCatalogs
			fetchText = directFetchReady
		case "bing_rss", "bing_news_rss":
			// Tolerate old settings without scheduling a feed for ordinary searches.
			continue
		case "rss_atom":
			kinds = []string{"rss"}
		case "sitemap", "searxng", "yacy", "local_cache":
			if id == "sitemap" {
				kinds = append(kinds, "rss")
			}
		case provider.MediaWikiID:
			source, err := provider.NewMediaWiki(cfg.MediaWikiSite, provider.Policy{Retain: true}, nil)
			if err != nil {
				return nil, nil, err
			}
			routes.sources[id] = source
			kinds = []string{provider.MediaWikiID, "web"}
		case provider.PyPIID:
			if len(cfg.PyPIAllowedLicenses) == 0 {
				return nil, nil, fmt.Errorf("PyPI requires an explicit retention license allowlist")
			}
			source, err := provider.NewPyPI(provider.Policy{Retain: true, Primary: true, AllowedLicenses: append([]string(nil), cfg.PyPIAllowedLicenses...)}, nil)
			if err != nil {
				return nil, nil, err
			}
			routes.sources[id] = source
			kinds = []string{provider.PyPIID}
		case provider.GitHubID, provider.HuggingFaceID, provider.ArxivID:
			licenses := cfg.ProviderAllowedLicenses[id]
			if len(licenses) == 0 {
				return nil, nil, fmt.Errorf("Research provider %q requires an explicit retention license allowlist", id)
			}
			policy := provider.Policy{Retain: true, Primary: true, AllowedLicenses: append([]string(nil), licenses...)}
			switch id {
			case provider.GitHubID:
				routes.sources[id] = provider.NewGitHub(policy, nil)
				kinds = []string{"github"}
			case provider.HuggingFaceID:
				routes.sources[id] = provider.NewHuggingFace(policy, nil)
				kinds = []string{"huggingface"}
			case provider.ArxivID:
				routes.sources[id] = provider.NewArxiv(policy, nil)
				kinds = []string{"arxiv"}
			}
		default:
			return nil, nil, fmt.Errorf("research provider %q is not a registered free acquisition route", id)
		}
		capability := c.Capability{ProviderID: id, SourceKinds: kinds, Search: true, FetchText: fetchText, Enabled: true, Ready: true, FreeAllowed: true, RequiresURL: id == "rss_atom" || id == "sitemap"}
		caps = append(caps, capability)
		if id == "searxng" {
			routes.searxng = capability
		}
	}
	return routes, caps, nil
}

// Research provider order and Browser Actor origin permission are both
// administrator-owned. Give Research its own map so the worker's existing
// web_gather search catalog retains its independent provider policy.
func configureResearchSearchProviders(cfg *config.Config, webProviders map[string]modulewebgather.SearchProvider) (map[string]modulewebgather.SearchProvider, error) {
	browser := cfg.Research.GoogleBrowserEnabled() && slices.Contains(cfg.Research.PermittedProviders, modulewebgather.GoogleBrowserSearchProvider)
	official := slices.Contains(cfg.Research.PermittedProviders, modulewebgather.GoogleCustomSearchProvider)
	if !browser && !official {
		return webProviders, nil
	}
	if browser && (!cfg.BrowserActor.Enabled || !slices.Contains(cfg.BrowserActor.AllowedOrigins, webgatherinfra.GoogleBrowserSearchOrigin)) {
		return nil, fmt.Errorf("Research google_browser requires browser_actor.enabled and %s in browser_actor.allowed_origins", webgatherinfra.GoogleBrowserSearchOrigin)
	}
	providers := make(map[string]modulewebgather.SearchProvider, len(webProviders)+2)
	for id, provider := range webProviders {
		providers[id] = provider
	}
	if browser {
		runner := browseractorinfra.NewRunner(browserActorConfigFromRuntime(cfg.BrowserActor))
		providers[modulewebgather.GoogleBrowserSearchProvider] = webgatherinfra.NewGoogleBrowserSearchProvider(runner).WithPersistentCooldown(cfg.Research.ArtifactRoot)
	}
	if official {
		if err := validateGoogleCustomSearchProjectLimit(cfg.Research); err != nil {
			return nil, err
		}
		key := googleSearchValue(cfg.GoogleSearchChat.APIKey, "GOOGLE_API_KEY_CHAT")
		engineID := googleSearchValue(cfg.GoogleSearchChat.SearchEngineID, "GOOGLE_SEARCH_ENGINE_ID_CHAT")
		if key == "" || engineID == "" {
			return nil, fmt.Errorf("Research google_custom_search requires the existing Chat Google search credentials")
		}
		providers[modulewebgather.GoogleCustomSearchProvider] = webgatherinfra.NewGoogleCustomSearchProvider(key, engineID)
	}
	return providers, nil
}

// The setting records an independently verified limit on the Google Cloud
// project containing the Chat API key. It does not configure Google's quota.
func validateGoogleCustomSearchProjectLimit(cfg config.ResearchConfig) error {
	if cfg.GoogleCustomSearchProjectDailyLimit < 1 || cfg.GoogleCustomSearchProjectDailyLimit > 100 {
		return fmt.Errorf("Research google_custom_search requires a verified Google project daily query limit of 1 to 100")
	}
	return nil
}
