package main

import (
	"context"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	coreresearch "github.com/Nyukimin/RenCrow_CORE/internal/application/research"
	webgatherapp "github.com/Nyukimin/RenCrow_CORE/internal/application/webgather"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

type publicSearchIndex interface {
	SearchURLs(context.Context, string) ([]string, string, error)
}

type publicWebDiscovery struct {
	index   publicSearchIndex
	fetcher coreresearch.Fetcher
}

var publicResearchLatinTerm = regexp.MustCompile(`[A-Za-z0-9]+(?:[._-][A-Za-z0-9]+)*`)
var publicResearchVersion = regexp.MustCompile(`\b[0-9]+(?:\.[0-9]+)+\b`)
var publicResearchCitationSuffix = regexp.MustCompile(`[。！？?！、, \t]*(?:出典(?:の)?(?:URL)?|根拠)(?:も|を)(?:教えて|示して)(?:ください)?[。！？?！ \t]*$`)

func publicWebResearchEligible(request c.Request) bool {
	return (request.Mode == "collect" || request.Mode == "investigate") &&
		slices.Equal(request.SourceKinds, []string{"web"}) && request.Provider == "" && len(request.SeedURLs) == 0 &&
		request.TimeWindow == nil && !request.Outputs.Evidence.RequirePrimary &&
		routing.AllowsSecondaryResearchSource(request.Objective)
}

func publicWebSearchQuery(request c.Request) string {
	if title := researchQuotedWorkTitle(request.Objective); title != "" {
		return title
	}
	query := strings.TrimSpace(publicResearchCitationSuffix.ReplaceAllString(request.Query, ""))
	if query == "" {
		query = strings.TrimSpace(publicResearchCitationSuffix.ReplaceAllString(request.Objective, ""))
	}
	latin := publicResearchLatinTerm.FindAllString(query, -1)
	if strings.ContainsFunc(query, func(r rune) bool { return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) }) &&
		len(latin) >= 2 && publicResearchVersion.MatchString(query) {
		// Preserve product, versions and literal identifiers across scripts.
		return strings.Join(latin, " ")
	}
	return query
}

func (s *publicWebDiscovery) discover(ctx context.Context, request c.Request) (engine.DiscoveryResult, error) {
	if !publicWebResearchEligible(request) {
		return engine.DiscoveryResult{Code: "blocked_by_policy"}, nil
	}
	query := publicWebSearchQuery(request)
	if query == "" || utf8.RuneCountInString(query) > 256 {
		return engine.DiscoveryResult{Code: "invalid_request"}, nil
	}
	if webgatherapp.ContainsCredentialLikeText(request.Objective) || webgatherapp.ContainsCredentialLikeText(query) {
		return engine.DiscoveryResult{Code: "blocked_by_policy"}, nil
	}
	urls, code, err := s.index.SearchURLs(ctx, query)
	if err != nil || code != "" {
		return engine.DiscoveryResult{Code: code}, err
	}
	// Prefer versioned detail pages to unversioned lists and drafts, preserving
	// the index's ranking within each group.
	version := publicResearchVersion.FindString(query)
	if version != "" {
		slices.SortStableFunc(urls, func(a, b string) int {
			return publicSearchVersionScore(b, version) - publicSearchVersionScore(a, version)
		})
	}
	var candidates []c.Candidate
	seen := make(map[string]bool)
	for _, target := range urls {
		if modulewebgather.PublicExcerptURL(target) != target || seen[target] {
			continue
		}
		seen[target] = true
		candidates = append(candidates, c.Candidate{
			URL: target, SourceKind: "web", ProviderID: modulewebgather.PublicWebSearchProvider,
			DiscoveredAt: time.Now().UTC(), QueryRef: modulewebgather.SHA256Text(query), Rank: len(candidates) + 1,
		})
		if len(candidates) >= min(4, request.Limits.Candidates) {
			break
		}
	}
	return engine.DiscoveryResult{Candidates: candidates}, nil
}

func publicSearchVersionScore(raw, version string) int {
	target, err := url.Parse(raw)
	if err != nil {
		return 0
	}
	// Releases use both dotted and separator-normalized version URLs.
	path := strings.NewReplacer("_", ".", "-", ".").Replace(strings.ToLower(target.Path))
	if !slices.Contains(publicResearchVersion.FindAllString(path, -1), version) {
		return 0
	}
	if strings.Contains(path, "/draft/") || strings.HasPrefix(target.Hostname(), "draft.") {
		return 1
	}
	return 2
}

func (s *publicWebDiscovery) acquire(ctx context.Context, request c.Request, candidate c.Candidate) (engine.AcquireResult, error) {
	if !publicWebResearchEligible(request) || candidate.SourceKind != "web" || candidate.ProviderID != modulewebgather.PublicWebSearchProvider ||
		modulewebgather.PublicExcerptURL(candidate.URL) != candidate.URL || candidate.QueryRef != modulewebgather.SHA256Text(publicWebSearchQuery(request)) {
		return engine.AcquireResult{Code: "blocked_by_policy"}, nil
	}
	fetched, err := s.fetcher.FetchURL(ctx, modulewebgather.FetchRequest{URL: candidate.URL, StoreStagingSet: true})
	if err != nil || fetched.Status != "ok" {
		code := string(fetched.ErrorCode)
		if strings.Contains(fetched.ErrorMessage, "robots policy did not authorize") {
			code = "robots_denied"
		}
		return engine.AcquireResult{Code: code}, err
	}
	authInterstitial, _ := fetched.Diagnostics["auth_interstitial"].(bool)
	if !modulewebgather.SamePublicExcerptOrigin(candidate.URL, fetched.FinalURL) || fetched.HTTPStatus != 200 || authInterstitial || len(fetched.SecurityWarnings) > 0 {
		return engine.AcquireResult{Code: "blocked_by_policy"}, nil
	}
	if title := researchQuotedWorkTitle(request.Objective); title != "" {
		want := strings.Join(primaryResearchWords(title), "")
		actual := strings.Join(primaryResearchWords(fetched.Title), "")
		if want == "" || !strings.Contains(actual, want) {
			return engine.AcquireResult{Code: "document_identity_mismatch"}, nil
		}
	}
	selector := routing.StripQuotedAndCode(request.Objective)
	if request.Query != request.Objective {
		selector += " " + routing.StripQuotedAndCode(request.Query)
	}
	excerpt, start, end := coreresearch.PublicEvidenceExcerpt(fetched.ExtractedText, selector)
	if excerpt == "" {
		return engine.AcquireResult{Code: "no_relevant_body_passage"}, nil
	}
	return engine.AcquireResult{Document: coreresearch.NewPublicEvidenceDocument(candidate, fetched, excerpt, start, end)}, nil
}
