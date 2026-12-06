package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

type movieCreditFixture map[string][]wg.MovieCredit

func (movieCreditFixture) Discover(context.Context, engine.DiscoveryRequest) (engine.DiscoveryResult, error) {
	panic("catalog discovery must use the official index")
}

func (fixture movieCreditFixture) Acquire(_ context.Context, candidate c.Candidate) (engine.AcquireResult, error) {
	body, err := json.Marshal(fixture[candidate.URL])
	return engine.AcquireResult{Document: c.Document{
		Text: string(body), OriginalURL: candidate.URL, FinalURL: candidate.URL, Primary: true,
	}}, err
}

func TestResearchMovieCreditCatalogRequiresMatchingAnchorAndVerifiedAlternative(t *testing.T) {
	const root = "https://studio.example.org/films/"
	const alternate = root + "second/"
	policy := configuredResearchSourcePolicy(config.ResearchConfig{
		PermittedProviders:            []string{wg.MovieCreditCatalogProvider},
		MovieCreditCatalogs:           map[string]string{"朝日映画社": root},
		PrimaryHosts:                  []string{"studio.example.org"},
		ProviderRetentionAllowedHosts: map[string][]string{wg.MovieCreditCatalogProvider: {"studio.example.org"}},
	})
	fixture := movieCreditFixture{
		root: {
			{Title: "最初の映画", Director: "竹崎 翔", URL: root + "first/"},
			{Title: "別人の映画", Director: "竹崎 健", URL: root + "others/"},
			{Title: "別サイトの映画", Director: "竹崎 翔", URL: "https://other.example.org/films/wrong/"},
			{Title: "二本目の映画", Director: "竹﨑 翔", URL: alternate},
		},
		alternate: {{Title: "二本目の映画", Director: "竹﨑 翔", URL: alternate}},
	}
	sources := &researchSources{web: fixture, policy: policy, movieCreditCatalogs: map[string]string{"朝日映画社": root}}
	request := engine.DiscoveryRequest{
		Request:  c.Request{Objective: "映画『最初の映画』を監督した竹崎翔について、監督した別の作品を朝日映画社の公式ページで確認して。出典も教えて。"},
		Provider: c.Capability{ProviderID: wg.MovieCreditCatalogProvider},
	}
	found, err := sources.Discover(context.Background(), request)
	if err != nil || len(found.Candidates) != 1 || found.Candidates[0].URL != alternate {
		t.Fatalf("expected linked alternate from the named official catalog, got %+v, %v", found, err)
	}
	candidate := found.Candidates[0]
	request.Request.Objective = "『最初の映画』の監督、竹崎翔がほかに監督した映画を朝日映画社の公式サイトで確認して。出典を教えて。"
	if found, err := sources.Discover(context.Background(), request); err != nil || len(found.Candidates) != 1 || found.Candidates[0].URL != alternate {
		t.Fatalf("natural paraphrase did not reach the official work: %+v, %v", found, err)
	}
	request.Request.Objective = "『最初の映画』を監督した竹崎翔ではなく竹崎健について、監督した別の映画を朝日映画社の公式ページで確認して。出典も教えて。"
	if found, err := sources.Discover(context.Background(), request); err != nil || len(found.Candidates) != 0 {
		t.Fatalf("a conflicting person mention must not select an alternate: %+v, %v", found, err)
	}
	if obtained, err := sources.Acquire(context.Background(), candidate); err != nil || obtained.Code != "" || !obtained.Document.Primary {
		t.Fatalf("official alternate credit did not verify: %+v, %v", obtained, err)
	}
	fixture[alternate][0].Director = "竹崎 健"
	if obtained, err := sources.Acquire(context.Background(), candidate); err != nil || obtained.Code != "document_identity_mismatch" {
		t.Fatalf("changed credit must fail verification: %+v, %v", obtained, err)
	}
	request.Request.Objective = "映画『最初の映画』を監督した竹崎健について、監督した別の作品を朝日映画社の公式ページで確認して。出典も教えて。"
	if found, err := sources.Discover(context.Background(), request); err != nil || len(found.Candidates) != 0 {
		t.Fatalf("unmatched director in the anchor work must yield no alternate: %+v, %v", found, err)
	}
}
