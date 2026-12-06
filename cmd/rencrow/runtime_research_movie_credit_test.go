package main

import (
	"context"
	"encoding/json"
	"strings"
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
		alternate:       {{Title: "二本目の映画", Director: "竹﨑 翔", URL: alternate}},
		root + "first/": {{Title: "最初の映画", Director: "竹崎 翔", URL: root + "first/"}},
	}
	sources := &researchSources{web: fixture, policy: policy, movieCreditCatalogs: map[string]string{"朝日映画社": root}}
	request := engine.DiscoveryRequest{
		Request:  c.Request{Objective: "映画『最初の映画』を監督した竹崎翔について、監督した別の作品を朝日映画社の公式ページで確認して。出典も教えて。"},
		Provider: c.Capability{ProviderID: wg.MovieCreditCatalogProvider},
	}
	found, err := sources.Discover(context.Background(), request)
	if err != nil || len(found.Candidates) != 2 || found.Candidates[0].URL != alternate || found.Candidates[1].URL != root+"first/" {
		t.Fatalf("expected linked alternate from the named official catalog, got %+v, %v", found, err)
	}
	for _, work := range found.Candidates {
		if acquired, err := sources.Acquire(context.Background(), work); err != nil || acquired.Code != "" || !acquired.Document.Primary {
			t.Fatalf("matched official credit did not verify: %+v, %v", acquired, err)
		}
	}
	candidate := found.Candidates[0]
	request.Request.Objective = "『最初の映画』の監督、竹崎翔がほかに監督した映画を朝日映画社の公式サイトで確認して。出典を教えて。"
	if found, err := sources.Discover(context.Background(), request); err != nil || len(found.Candidates) != 2 || found.Candidates[0].URL != alternate || found.Candidates[1].URL != root+"first/" {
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

func TestScopedMovieCreditObjectiveRequiresTwoPrimaryMatchingCredits(t *testing.T) {
	const index = "https://studio.example.org/films/"
	catalogs := map[string]string{"朝日映画社": index}
	document := func(path, title, director string) c.Document {
		canonical := index + path
		body, err := json.Marshal([]wg.MovieCredit{{Title: title, Director: director, URL: canonical}})
		if err != nil {
			t.Fatal(err)
		}
		return c.Document{
			ProviderID: wg.MovieCreditCatalogProvider, OriginalURL: canonical, FinalURL: canonical,
			Primary: true, Complete: true, RetentionAllowed: true, Text: string(body),
		}
	}
	request := engine.AnalysisRequest{
		Objective: "映画『最初の映画』を監督した竹崎翔について、同姓同名の人物と区別できるよう、監督した別の作品を朝日映画社の公式ページで確認して。出典も教えて。",
		Collection: c.Collection{Documents: []c.Document{
			document("first/", "最初の映画", "竹崎 翔"),
			document("second/", "二本目の映画", "竹﨑 翔"),
		}},
	}
	if objective := scopedMovieCreditObjective(request, catalogs); !strings.Contains(objective, "『最初の映画』と、別作品『二本目の映画』の監督クレジットに竹崎翔") ||
		!strings.Contains(objective, "それぞれの作品") {
		t.Fatalf("unexpected evidence scope in analysis objective: %q", objective)
	}
	wrongDirector := request
	wrongDirector.Collection.Documents = []c.Document{request.Collection.Documents[0], document("second/", "二本目の映画", "竹崎 健")}
	if objective := scopedMovieCreditObjective(wrongDirector, catalogs); objective != "" {
		t.Fatalf("mismatched credit changed the analysis objective: %q", objective)
	}
	missingAnchor := request
	missingAnchor.Collection.Documents = request.Collection.Documents[1:]
	if objective := scopedMovieCreditObjective(missingAnchor, catalogs); objective != "" {
		t.Fatalf("single work changed the analysis objective: %q", objective)
	}
	request.Objective = "朝日映画社の公式ページで二本目の映画の公開年を確認して。"
	if objective := scopedMovieCreditObjective(request, catalogs); objective != "" {
		t.Fatalf("unrelated request changed the analysis objective: %q", objective)
	}
}
