package main

import (
	"context"
	"strings"
	"unicode/utf8"

	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

type researchGoogleResultLinks interface {
	PublisherLinks(context.Context, string, string, string) ([]string, error)
}

// Mio can pass the entire question for ISBN verification. Keep the work,
// author or publisher qualifier, edition and identifiers as search terms.
func googlePublisherSearchQuery(request c.Request, title, prefix string) string {
	query := strings.TrimSpace(request.Query)
	quoted := quotedWorkTitle.FindStringIndex(query)
	if prefix == modulewebgather.ShinchoshaBookLinkPrefix && quoted != nil &&
		(query == strings.TrimSpace(request.Objective) || strings.ContainsAny(query, "。！？")) {
		terms := make([]string, 0, 6)
		qualifier := strings.TrimSpace(query[:quoted[0]])
		if qualifier != "" && utf8.RuneCountInString(qualifier) <= 24 && !strings.ContainsAny(qualifier, "、。！？?!：:") {
			terms = append(terms, qualifier)
		}
		terms = append(terms, title)
		detail := strings.ToLower(query[quoted[1]:])
		for _, term := range []string{"文庫", "単行本", "新書", "電子書籍", "isbn", "出版社", "版元"} {
			if strings.Contains(detail, term) {
				if term == "isbn" {
					term = "ISBN"
				}
				terms = append(terms, term)
			}
		}
		return strings.Join(terms, " ")
	}
	if !strings.Contains(query, title) {
		query = strings.TrimSpace(query + ` "` + title + `"`)
	}
	return query
}

func (s *researchSources) googlePublisherCandidates(ctx context.Context, request engine.DiscoveryRequest, hits []c.Candidate, title, prefix string) ([]c.Candidate, error) {
	if s.policy == nil {
		return nil, nil
	}
	limit := request.Request.Limits.Candidates
	if limit <= 0 {
		limit = modulewebgather.DefaultSearchLimit
	}
	var candidates []c.Candidate
	seen := make(map[string]bool)
	appendCandidate := func(hit c.Candidate, target, parent string) {
		if len(candidates) >= limit || seen[target] || !strings.HasPrefix(target, "https://"+prefix) || !modulewebgather.IsPublisherWorkURL(target) {
			return
		}
		hit.URL, hit.Title, hit.Snippet = target, title, ""
		hit.StableID = modulewebgather.SHA256Text(target)
		hit.LinkedFrom = parent
		if retained, primary := s.policy(ctx, hit); !retained || !primary {
			return
		}
		seen[target] = true
		candidates = append(candidates, hit)
	}
	for _, hit := range hits {
		retained, primary := s.policy(ctx, hit)
		if !retained || !primary || seen[hit.URL] {
			continue
		}
		seen[hit.URL] = true
		candidates = append(candidates, hit)
		if len(candidates) == limit {
			break
		}
	}
	if len(candidates) > 0 || s.googleResultLinks == nil || s.publisherLinks == nil || !s.publisherPrefixes[prefix] {
		return candidates, nil
	}
	for _, hit := range hits {
		links, err := s.googleResultLinks.PublisherLinks(ctx, hit.URL, title, prefix)
		if err != nil {
			return nil, err
		}
		for _, link := range links {
			appendCandidate(hit, link, hit.URL)
		}
		if len(candidates) > 0 {
			break
		}
	}
	return candidates, nil
}
