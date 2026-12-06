package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

// This route handles alternate works of a director identified by one anchor
// work. Other open-ended person questions keep the standard discovery path.
var anchorMovieDirector = regexp.MustCompile(`^(?:を監督した|の監督[、, 	　]*)([^、,。！？\r\n]{1,48}?)(?:について|[、,]|が(?:ほかに|他に|別に)?監督)`)
var alternateMovieRequest = regexp.MustCompile(`別(?:の)?(?:作品|映画)|(?:他|ほか)(?:の|に)(?:[[:space:]　]*監督した)?(?:作品|映画)`)

func namedMovieDirector(objective string) string {
	title := quotedWorkTitle.FindStringIndex(objective)
	if title == nil {
		return ""
	}
	matches := anchorMovieDirector.FindStringSubmatch(objective[title[1]:])
	if len(matches) != 2 {
		return ""
	}
	return movieCreditName(matches[1])
}

func movieCreditSource(catalogs map[string]string, objective string) string {
	if !routing.ExplicitSourceVerification(objective) || researchQuotedWorkTitle(objective) == "" ||
		namedMovieDirector(objective) == "" || !alternateMovieRequest.MatchString(quotedWorkTitle.ReplaceAllString(objective, "")) {
		return ""
	}
	var source string
	for name, index := range catalogs {
		if strings.Contains(objective, name+"の公式") {
			if source != "" {
				return ""
			}
			source = index
		}
	}
	return source
}

func movieCreditCatalogContains(index, raw string) bool {
	root, err := url.Parse(index)
	if err != nil || root.Scheme != "https" || root.Host == "" || root.Port() != "" ||
		root.User != nil || root.RawQuery != "" || root.ForceQuery || root.Fragment != "" || root.Path == "/" ||
		!strings.HasSuffix(root.Path, "/") {
		return false
	}
	canonical, err := wg.NormalizeURL(raw, false)
	if err != nil || canonical != raw {
		return false
	}
	page, err := url.Parse(raw)
	if err != nil || page.Scheme != root.Scheme || page.Host != root.Host || page.RawQuery != "" ||
		page.ForceQuery || page.Fragment != "" || page.RawPath != "" {
		return false
	}
	if page.Path == root.Path {
		return true
	}
	relative := strings.TrimSuffix(strings.TrimPrefix(page.Path, root.Path), "/")
	return strings.HasPrefix(page.Path, root.Path) && relative != "" && !strings.Contains(relative, "/") && relative != "." && relative != ".."
}

func movieCreditName(name string) string {
	// The publisher may use the Japanese name form 﨑 in its credit.
	return strings.ReplaceAll(strings.Join(strings.Fields(name), ""), "﨑", "崎")
}

func (s *researchSources) discoverMovieCredits(ctx context.Context, input engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
	index := movieCreditSource(s.movieCreditCatalogs, input.Request.Objective)
	if index == "" || s.web == nil {
		return engine.DiscoveryResult{Code: "unavailable"}, nil
	}
	title := researchQuotedWorkTitle(input.Request.Objective)
	indexCandidate := c.Candidate{ProviderID: wg.MovieCreditCatalogProvider, SourceKind: "web", URL: index, StableID: index}
	if retained, primary := s.policy(ctx, indexCandidate); !retained || !primary {
		return engine.DiscoveryResult{Code: "blocked_by_policy"}, nil
	}
	fetched, err := s.web.Acquire(ctx, indexCandidate)
	if err != nil || fetched.Code != "" || fetched.Document.FinalURL != index {
		return engine.DiscoveryResult{Code: "search_failed"}, err
	}
	var credits []wg.MovieCredit
	if err := json.Unmarshal([]byte(fetched.Document.Text), &credits); err != nil {
		return engine.DiscoveryResult{Code: "search_failed"}, err
	}
	director := namedMovieDirector(input.Request.Objective)
	anchorCredit := false
	for _, credit := range credits {
		if credit.Title == title && movieCreditName(credit.Director) == director &&
			credit.URL != index && movieCreditCatalogContains(index, credit.URL) {
			anchorCredit = true
			break
		}
	}
	if !anchorCredit {
		return engine.DiscoveryResult{}, nil
	}
	for _, credit := range credits {
		if credit.Title == title || movieCreditName(credit.Director) != director ||
			credit.URL == index || !movieCreditCatalogContains(index, credit.URL) {
			continue
		}
		candidate := c.Candidate{
			ProviderID: wg.MovieCreditCatalogProvider, SourceKind: "web", URL: credit.URL, StableID: credit.URL,
			Title: credit.Title, Snippet: credit.Director, Rank: 1, DiscoveredAt: time.Now().UTC(),
			QueryRef: fmt.Sprintf("%x", sha256.Sum256([]byte(input.Request.Objective))),
		}
		return engine.DiscoveryResult{Candidates: []c.Candidate{candidate}}, nil
	}
	return engine.DiscoveryResult{}, nil
}

func movieCreditDocumentMatches(candidate c.Candidate, document c.Document) bool {
	if candidate.Title == "" || candidate.Snippet == "" || candidate.URL != document.OriginalURL ||
		candidate.URL != document.FinalURL {
		return false
	}
	var credits []wg.MovieCredit
	if json.Unmarshal([]byte(document.Text), &credits) != nil {
		return false
	}
	for _, credit := range credits {
		if credit.URL == candidate.URL && credit.Title == candidate.Title &&
			movieCreditName(credit.Director) == movieCreditName(candidate.Snippet) {
			return true
		}
	}
	return false
}
