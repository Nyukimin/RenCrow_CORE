package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

var quotedBookTitle = regexp.MustCompile(`「([^「」『』]+)」|『([^「」『』]+)』`)

func researchPublisherTitle(r c.Request) string {
	for _, text := range []string{r.Objective, r.Query} {
		if !strings.Contains(strings.ToLower(text), "isbn") &&
			!(strings.Contains(text, "出版社") && (strings.Contains(text, "文庫") || strings.Contains(text, "書籍") || strings.Contains(text, "版元"))) {
			continue
		}
		matches := quotedBookTitle.FindAllStringSubmatch(text, 2)
		if len(matches) != 1 {
			continue
		}
		title := strings.TrimSpace(matches[0][1] + matches[0][2])
		if title != "" && len([]rune(title)) <= 128 && !strings.ContainsAny(title, "\x22\x5c") &&
			strings.IndexFunc(title, unicode.IsControl) < 0 {
			return title
		}
	}
	return ""
}

type researchPublisherLinkFinder interface {
	ExternalLinksByTitle(context.Context, string, string) ([]string, error)
}

func (s *researchSources) discoveryEligible(input engine.DiscoveryRequest) bool {
	return input.Provider.ProviderID != modulewebgather.MediaWikiPublisherLinksProvider ||
		s.publisherLinks != nil && researchPublisherTitle(input.Request) != ""
}

func (s *researchSources) discoverPublisherBooks(ctx context.Context, input engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
	title := researchPublisherTitle(input.Request)
	if s.publisherLinks == nil || s.policy == nil || title == "" {
		return engine.DiscoveryResult{Code: "unavailable"}, nil
	}
	links, err := s.publisherLinks.ExternalLinksByTitle(ctx, title, modulewebgather.ShinchoshaBookLinkPrefix)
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
		if !modulewebgather.IsShinchoshaBookURL(link) || seen[link] {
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
