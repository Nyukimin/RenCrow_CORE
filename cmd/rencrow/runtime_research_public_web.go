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
	domainsecurity "github.com/Nyukimin/RenCrow_CORE/internal/domain/security"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

type publicSearchIndex interface {
	SearchURLs(context.Context, string) ([]string, string, error)
}

type publicEvidenceSelector interface {
	SelectPublicEvidence(context.Context, engine.AcquisitionRequest, string, string, int) (string, int, int, error)
}

type publicWebDiscovery struct {
	index    publicSearchIndex
	fetcher  coreresearch.Fetcher
	selector publicEvidenceSelector
}

// Indexes may distinguish typeset apostrophes from their plain-text forms.
var publicResearchApostrophes = strings.NewReplacer("‘", "'", "’", "'", "ʼ", "'")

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
		return publicResearchApostrophes.Replace(title)
	}
	query := strings.TrimSpace(publicResearchCitationSuffix.ReplaceAllString(request.Query, ""))
	if query == "" {
		query = strings.TrimSpace(publicResearchCitationSuffix.ReplaceAllString(request.Objective, ""))
	}
	query = publicResearchApostrophes.Replace(query)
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
	// For versions with a canonical detail page, do not spend extra fetches
	// on less specific pages from the same publisher.
	canonicalVersions := make(map[string]bool)
	for _, target := range urls {
		if version != "" && publicSearchVersionScore(target, version) == 2 {
			parsed, _ := url.Parse(target)
			canonicalVersions[parsed.Host] = true
		}
	}
	var candidates []c.Candidate
	seen := make(map[string]bool)
	for _, target := range urls {
		if modulewebgather.PublicExcerptURL(target) != target || seen[target] {
			continue
		}
		parsed, _ := url.Parse(target)
		if canonicalVersions[parsed.Host] && publicSearchVersionScore(target, version) < 2 {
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

func (s *publicWebDiscovery) acquire(ctx context.Context, input engine.AcquisitionRequest) (engine.AcquireResult, error) {
	request, candidate := input.Request, input.Candidate
	if !publicWebResearchEligible(request) || candidate.SourceKind != "web" || candidate.ProviderID != modulewebgather.PublicWebSearchProvider ||
		modulewebgather.PublicExcerptURL(candidate.URL) != candidate.URL || candidate.QueryRef != modulewebgather.SHA256Text(publicWebSearchQuery(request)) ||
		(candidate.LinkedFrom != "" && !modulewebgather.SamePublicExcerptOrigin(candidate.LinkedFrom, candidate.URL)) {
		return engine.AcquireResult{Code: "blocked_by_policy"}, nil
	}
	fetched, err := s.fetcher.FetchURL(ctx, modulewebgather.FetchRequest{URL: candidate.URL, Extractor: modulewebgather.PublicExcerptExtractor, StoreStagingSet: true})
	if err != nil || fetched.Status != "ok" {
		code := string(fetched.ErrorCode)
		if strings.Contains(fetched.ErrorMessage, "robots policy did not authorize") {
			code = "robots_denied"
		}
		return engine.AcquireResult{Code: code}, err
	}
	authInterstitial, _ := fetched.Diagnostics["auth_interstitial"].(bool)
	if !modulewebgather.SamePublicExcerptOrigin(candidate.URL, fetched.FinalURL) || fetched.HTTPStatus != 200 || authInterstitial ||
		len(fetched.SecurityWarnings) > 0 || len(domainsecurity.DetectPromptInjectionWarnings(fetched.Title)) > 0 ||
		webgatherapp.ContainsCredentialLikeText(fetched.Title) {
		return engine.AcquireResult{Code: "blocked_by_policy"}, nil
	}
	title := researchQuotedWorkTitle(request.Objective)
	if title != "" && candidate.LinkedFrom == "" {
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
	if s.selector != nil && (title != "" || excerpt == "") {
		semantic, first, last, selectionErr := s.selector.SelectPublicEvidence(ctx, input, fetched.FinalURL, fetched.ExtractedText, start)
		if selectionErr != nil {
			return engine.AcquireResult{Code: "analysis_budget_unavailable"}, selectionErr
		}
		if semantic != "" {
			excerpt, start, end = semantic, first, last
		}
	}
	if excerpt == "" {
		return engine.AcquireResult{Code: "no_relevant_body_passage"}, nil
	}
	result := engine.AcquireResult{Document: coreresearch.NewPublicEvidenceDocument(candidate, fetched, excerpt, start, end)}
	if candidate.LinkedFrom == "" {
		result.LinkedURL = publicResearchRelevantLink(fetched.FinalURL, fetched.BodyLinks, excerpt, selector)
	}
	return result, nil
}

func publicResearchRelevantLink(parent string, links []modulewebgather.BodyLink, excerpt, objective string) string {
	questionWords := primaryResearchWords(objective)
	passage := strings.ToLower(excerpt)
	best, bestScore := "", 0
	for _, link := range links {
		if !modulewebgather.SamePublicExcerptOrigin(parent, link.URL) || !strings.Contains(passage, strings.ToLower(link.Label)) {
			continue
		}
		score := 0
		for _, word := range primaryResearchWords(link.Label) {
			if utf8.RuneCountInString(word) >= 4 && (slices.Contains(questionWords, word) || strings.Contains(strings.ToLower(objective), word)) {
				score++
			}
		}
		if score > bestScore {
			best, bestScore = link.URL, score
		}
	}
	return best
}
