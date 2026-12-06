package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

var quotedWorkTitle = regexp.MustCompile(`「([^「」『』]+)」|『([^「」『』]+)』`)

func researchPublisherWork(r c.Request) (title, prefix string) {
	if routing.ExplicitEigaWorkPageVerification(r.Objective) || routing.ExplicitFilmReleaseYearRequest(r.Objective) {
		return researchQuotedWorkTitle(r.Objective), modulewebgather.EigaMovieLinkPrefix
	}
	for _, text := range []string{r.Objective, r.Query} {
		if !strings.Contains(strings.ToLower(text), "isbn") &&
			!(strings.Contains(text, "出版社") && (strings.Contains(text, "文庫") || strings.Contains(text, "書籍") || strings.Contains(text, "版元"))) {
			continue
		}
		if title := researchQuotedWorkTitle(text); title != "" {
			return title, modulewebgather.ShinchoshaBookLinkPrefix
		}
	}
	return "", ""
}

func researchQuotedWorkTitle(text string) string {
	matches := quotedWorkTitle.FindAllStringSubmatch(text, 2)
	if len(matches) != 1 {
		return ""
	}
	title := strings.TrimSpace(matches[0][1] + matches[0][2])
	if title == "" || len([]rune(title)) > 128 || strings.ContainsAny(title, "\x22\x5c") ||
		strings.IndexFunc(title, unicode.IsControl) >= 0 {
		return ""
	}
	return title
}

func researchPublisherTitleMatches(candidate c.Candidate, publishedTitle string) bool {
	if candidate.Title == "" {
		return false
	}
	publishedTitle = strings.TrimSpace(publishedTitle)
	if modulewebgather.IsEigaMovieURL(candidate.URL) {
		title, _, found := strings.Cut(publishedTitle, " : ")
		return found && title == candidate.Title && strings.HasSuffix(publishedTitle, " - 映画.com")
	}
	return strings.HasPrefix(publishedTitle, "『"+candidate.Title+"』")
}

type researchPublisherLinkFinder interface {
	ExternalLinksByTitle(context.Context, string, string) ([]string, error)
}

func (s *researchSources) discoveryEligible(input engine.DiscoveryRequest) bool {
	if input.Provider.ProviderID != modulewebgather.MediaWikiPublisherLinksProvider {
		return true
	}
	title, prefix := researchPublisherWork(input.Request)
	return s.publisherLinks != nil && title != "" && s.publisherPrefixes[prefix]
}

func (s *researchSources) discoverPublisherWorks(ctx context.Context, input engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
	if s.policy == nil || !s.discoveryEligible(input) {
		return engine.DiscoveryResult{Code: "unavailable"}, nil
	}
	title, prefix := researchPublisherWork(input.Request)
	links, err := s.publisherLinks.ExternalLinksByTitle(ctx, title, prefix)
	if err != nil {
		return engine.DiscoveryResult{Code: "search_failed"}, err
	}
	limit := input.Request.Limits.Candidates
	if limit <= 0 || limit > 20 {
		limit = 20
	}
	result := engine.DiscoveryResult{Candidates: make([]c.Candidate, 0)}
	seen := map[string]bool{}
	for _, link := range links {
		if !strings.HasPrefix(link, "https://"+prefix) || !modulewebgather.IsPublisherWorkURL(link) || seen[link] {
			continue
		}
		candidate := c.Candidate{
			ProviderID: input.Provider.ProviderID, SourceKind: "web", URL: link,
			StableID: link, DiscoveredAt: time.Now().UTC(),
			QueryRef: fmt.Sprintf("%x", sha256.Sum256([]byte(title))), Rank: len(result.Candidates) + 1, Title: title,
		}
		if retained, primary := s.policy(ctx, candidate); !retained || !primary {
			continue
		}
		seen[link] = true
		result.Candidates = append(result.Candidates, candidate)
		if len(result.Candidates) == limit {
			break
		}
	}
	return result, nil
}
