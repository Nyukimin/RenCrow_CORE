package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	coreresearch "github.com/Nyukimin/RenCrow_CORE/internal/application/research"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	webgatherinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

const (
	registeredPrimaryFeedLimit  = 3
	registeredPrimaryItemLimit  = 64
	registeredPrimaryCandidates = 3
)

var rfcDocumentNumber = regexp.MustCompile(`(?i)\bRFC[ \t　-]*#?[ \t　]*(0*[1-9][0-9]{0,5})\b`)
var rfcEditorPublication = regexp.MustCompile(`^https://www\.rfc-editor\.org/rfc/rfc[1-9][0-9]{0,5}\.html$`)

type registeredPrimaryFeedStore interface {
	ListSourceRegistryEntries(context.Context, bool) ([]l1sqlite.L1SourceRegistryEntry, error)
}

type registeredPrimaryDiscovery struct {
	store   registeredPrimaryFeedStore
	feed    wg.SearchProvider
	feedIDs []string
	policy  coreresearch.SourcePolicy
}

func attachRegisteredPrimaryDiscovery(routes *researchSources, capabilities []c.Capability, feedIDs []string, staging coreresearch.L1StagingStore) {
	for _, cap := range capabilities {
		if cap.ProviderID == wg.RegisteredPrimaryProvider {
			feeds, _ := staging.(registeredPrimaryFeedStore)
			routes.registeredPrimary = &registeredPrimaryDiscovery{
				store: feeds, feed: webgatherinfra.NewPublicFeedDiscoveryProvider(), feedIDs: slices.Clone(feedIDs), policy: routes.policy,
			}
			return
		}
	}
}

// A single RFC identifier is a persistent label for one official publication.
// Multiple identifiers require separate evidence, so they stay with ordinary search.
func rfcEditorDocument(objective string) string {
	if !routing.ExplicitSourceVerification(objective) {
		return ""
	}
	matches := rfcDocumentNumber.FindAllStringSubmatch(routing.StripQuotedAndCode(objective), 2)
	if len(matches) != 1 {
		return ""
	}
	number, err := strconv.ParseUint(matches[0][1], 10, 32)
	if err != nil {
		return ""
	}
	return "https://www.rfc-editor.org/rfc/rfc" + strconv.FormatUint(number, 10) + ".html"
}

func (d *registeredPrimaryDiscovery) eligible(request c.Request) bool {
	return d.policy != nil && (rfcEditorDocument(request.Objective) != "" ||
		request.Outputs.Evidence.RequirePrimary && d.store != nil && len(d.feedIDs) != 0 &&
			(request.TimeWindow != nil || routing.ExplicitGenericPrimaryEvidence(request.Objective) || routing.ExplicitNamedPublisherFeed(request.Objective)))
}

func (d *registeredPrimaryDiscovery) discover(ctx context.Context, request c.Request) (engine.DiscoveryResult, error) {
	if d == nil || !d.eligible(request) {
		return engine.DiscoveryResult{Code: "unavailable"}, nil
	}
	if target := rfcEditorDocument(request.Objective); target != "" {
		candidate := primaryWebCandidate(target, "RFC Editor", target)
		if allowed, primary := d.policy(ctx, candidate); allowed && primary {
			candidate.Rank = 1
			return engine.DiscoveryResult{Candidates: []c.Candidate{candidate}}, nil
		}
		return engine.DiscoveryResult{Code: "blocked_by_policy"}, nil
	}
	return d.discoverFeedArticles(ctx, request)
}

func (d *registeredPrimaryDiscovery) authorizedCandidate(ctx context.Context, candidate c.Candidate) (bool, error) {
	if d == nil {
		return false, nil
	}
	if rfcEditorPublication.MatchString(candidate.URL) && candidate.QueryRef == candidate.URL {
		return true, nil
	}
	article := primaryRegisteredURL(candidate.URL)
	if d.store == nil || article == nil {
		return false, nil
	}
	entries, err := d.store.ListSourceRegistryEntries(ctx, true)
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		source := primaryRegisteredURL(entry.URL)
		if entry.Enabled && slices.Contains(d.feedIDs, entry.SourceID) &&
			(entry.Kind == l1sqlite.L1SourceKindRSS || entry.Kind == l1sqlite.L1SourceKindAtom) &&
			source != nil && source.String() == candidate.QueryRef && source.Host == article.Host {
			return true, nil
		}
	}
	return false, nil
}

func (d *registeredPrimaryDiscovery) discoverFeedArticles(ctx context.Context, request c.Request) (engine.DiscoveryResult, error) {
	feeds, err := d.matchingFeeds(ctx, request.Objective)
	if err != nil {
		return engine.DiscoveryResult{Code: "registry_unavailable"}, err
	}
	type match struct {
		candidate c.Candidate
		score     int
	}
	var found []match
	var feedErr error
	quotedTitle := researchQuotedWorkTitle(request.Objective)
	queries := primaryResearchWords(request.Query)
	for _, source := range feeds {
		response, err := d.feed.Search(ctx, wg.SearchRequest{Query: source.String(), Provider: "rss_atom", Limit: registeredPrimaryItemLimit})
		if err != nil {
			feedErr = err
			continue
		}
		for _, item := range response.Results {
			article := primaryRegisteredURL(item.URL)
			if article == nil || article.Host != source.Host || article.String() == source.String() {
				continue
			}
			if window := request.TimeWindow; window != nil {
				publication := wg.ParsePublishedAt(item.PublishedAt)
				if publication.IsZero() || publication.Before(window.Since) || !publication.Before(window.Until) {
					continue
				}
			}
			score := primaryFeedTitleScore(item.Title, quotedTitle, queries)
			candidate := primaryWebCandidate(article.String(), item.Title, source.String())
			if retained, primary := d.policy(ctx, candidate); score > 0 && retained && primary {
				found = append(found, match{candidate: candidate, score: score})
			}
		}
	}
	slices.SortStableFunc(found, func(a, b match) int { return b.score - a.score })
	candidates := make([]c.Candidate, 0, registeredPrimaryCandidates)
	seen := map[string]bool{}
	for _, match := range found {
		candidate := match.candidate
		if seen[candidate.URL] {
			continue
		}
		seen[candidate.URL] = true
		candidate.Rank = len(candidates) + 1
		candidates = append(candidates, candidate)
		if len(candidates) >= registeredPrimaryCandidates {
			break
		}
	}
	if len(candidates) == 0 && feedErr != nil {
		return engine.DiscoveryResult{Code: "registered_feed_unavailable"}, feedErr
	}
	return engine.DiscoveryResult{Candidates: candidates}, nil
}

func (d *registeredPrimaryDiscovery) matchingFeeds(ctx context.Context, objective string) ([]*url.URL, error) {
	if d.store == nil || len(d.feedIDs) == 0 {
		return nil, nil
	}
	entries, err := d.store.ListSourceRegistryEntries(ctx, true)
	if err != nil {
		return nil, err
	}
	feeds := make([]*url.URL, 0, registeredPrimaryFeedLimit)
	for _, id := range d.feedIDs {
		for _, entry := range entries {
			if entry.SourceID != id || !entry.Enabled || (entry.Kind != l1sqlite.L1SourceKindRSS && entry.Kind != l1sqlite.L1SourceKindAtom) {
				continue
			}
			source := primaryRegisteredURL(entry.URL)
			if source == nil || !matchesRequestedPublisher(objective, entry, source.Hostname()) {
				continue
			}
			if retained, primary := d.policy(ctx, primaryWebCandidate(source.String(), "", "")); retained && primary {
				feeds = append(feeds, source)
			}
			break
		}
		if len(feeds) == registeredPrimaryFeedLimit {
			break
		}
	}
	return feeds, nil
}

func primaryWebCandidate(rawURL, title, queryRef string) c.Candidate {
	return c.Candidate{
		ProviderID: wg.RegisteredPrimaryProvider, SourceKind: "web",
		URL: rawURL, Title: title, QueryRef: queryRef, StableID: fmt.Sprintf("%x", sha256.Sum256([]byte(rawURL))),
		DiscoveredAt: time.Now().UTC(),
	}
}

func primaryRegisteredURL(raw string) *url.URL {
	value, err := wg.NormalizeURL(raw, false)
	if err != nil {
		return nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Port() != "" || parsed.User != nil {
		return nil
	}
	return parsed
}

func matchesRequestedPublisher(objective string, entry l1sqlite.L1SourceRegistryEntry, host string) bool {
	if !routing.ExplicitNamedPublisherFeed(objective) &&
		(routing.ExplicitGenericPrimaryEvidence(objective) || routing.AllowsSecondaryResearchSource(objective)) {
		return true
	}
	question := strings.Join(primaryResearchWords(objective), "")
	title, _ := entry.Meta["title"].(string)
	label := primaryResearchWords(title)
	if len(label) > 0 {
		last := label[len(label)-1]
		if last == "blog" || last == "news" || last == "announcements" {
			label = label[:len(label)-1]
		}
	}
	name := strings.Join(label, "")
	if len([]rune(name)) >= 3 && strings.Contains(question, name) {
		return true
	}
	hostName := strings.TrimPrefix(host, "www.")
	return strings.Contains(strings.ToLower(objective), hostName)
}

func primaryResearchWords(value string) []string {
	return strings.FieldsFunc(strings.ToLower(value), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	})
}

func primaryFeedTitleScore(title, quotedTitle string, query []string) int {
	titleWords := primaryResearchWords(title)
	if quotedTitle != "" {
		phrase := strings.Join(primaryResearchWords(quotedTitle), "")
		if phrase != "" && strings.Contains(strings.Join(titleWords, ""), phrase) {
			return 1
		}
		return 0
	}
	score := 0
	for _, word := range titleWords {
		if len([]rune(word)) >= 4 && slices.Contains(query, word) {
			score++
		}
	}
	return score
}
