package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	coreresearch "github.com/Nyukimin/RenCrow_CORE/internal/application/research"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/toolloop"
	webgatherapp "github.com/Nyukimin/RenCrow_CORE/internal/application/webgather"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	webgatherinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	"github.com/Nyukimin/RenCrow_CORE/modules/browseractor"
	"github.com/Nyukimin/RenCrow_CORE/modules/core"
	wg "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
)

type researchFollowUpBrowserFixture struct {
	sources map[string]string
	queries []string
}

type researchFollowUpRawFetch func(string) (wg.FetchArtifact, error)

func (f researchFollowUpRawFetch) Fetch(_ context.Context, address string, _ wg.FetchPolicy) (wg.FetchArtifact, error) {
	return f(address)
}

func (fixture *researchFollowUpBrowserFixture) Run(_ context.Context, request browseractor.RunRequest) (browseractor.RunResponse, error) {
	page, err := url.Parse(request.StartURL)
	if err != nil {
		return browseractor.RunResponse{}, err
	}
	query := page.Query().Get("q")
	fixture.queries = append(fixture.queries, query)
	source, ok := fixture.sources[query]
	if !ok {
		return browseractor.RunResponse{}, fmt.Errorf("unexpected Google query %q", query)
	}
	return browseractor.RunResponse{
		Status: browseractor.StatusCompleted, FinalURL: request.StartURL,
		Actions: []browseractor.ActionResult{{Type: "capture", Status: browseractor.StatusCompleted,
			Capture: &browseractor.Capture{Kind: "links", SourceURL: request.StartURL, Links: []browseractor.CaptureLink{{URL: source, Title: "Research source fixture"}}}}},
	}, nil
}

type researchFollowUpGatewayStep struct {
	operation string
	response  any
}

func researchFollowUpProposals(id string, lines []string, paragraph string, unresolved ...string) researchFollowUpGatewayStep {
	return researchFollowUpGatewayStep{"document_understanding", map[string]any{
		"claims":     []map[string]any{{"id": id, "text": strings.Join(lines, "\n"), "paragraph_ids": []string{paragraph}}},
		"unresolved": append([]string{}, unresolved...),
	}}
}

func researchFollowUpVerification(paragraph string, rejectedCheck int) researchFollowUpGatewayStep {
	checks := make([]map[string]any, 0, 3)
	for index := 1; index <= 3; index++ {
		verdict := "supported"
		if index == rejectedCheck {
			verdict = "contradicted"
		}
		checks = append(checks, map[string]any{"claim_id": fmt.Sprintf("answer-1-check-%d", index), "verdict": verdict, "paragraph_ids": []string{paragraph}})
	}
	return researchFollowUpGatewayStep{"claim_evidence_check", map[string]any{"checks": checks}}
}

func TestResearchFollowUpRunsOrdinaryGoogleAndGateway(t *testing.T) {
	const filmQuestion = "映画『落下の解剖学』のラストシーンについて、監督はインタビューでどう説明していますか。発言の出典も示してください。"
	const filmIssue = "監督がインタビューで語ったラストシーンの説明"
	const filmClue = "Anatomie d’une chute Justine Triet"
	const filmCredit = "Anatomie d’une chute — réalisation : Justine Triet"
	const filmQuote = "I wanted the audience to make its own decision."
	const filmAnswer = "監督は、観客に自分で判断してほしかったと説明した。"
	const filmLinkLabel = "監督インタビュー"
	const workURL = "https://example.org/film/work"
	const interviewURL = "https://example.org/film/interview"
	const linkedInterviewURL = "https://interview.example.org/film/interview"
	const publisherURL = "https://example.org/publisher/work"
	const isbnQuestion = "宮部みゆき『火車』の文庫版のISBNを、出版社のページで確認して"
	const isbnIssue = "宮部みゆき『火車』の文庫版ISBN"
	const paperbackISBN = "978-4-10-136918-1"
	const hardcoverISBN = "978-4-10-602601-0"
	const rejectedSpeech = "監督は最後の場面を『未検証の決め台詞』と説明した。"
	const publisherText = "宮部みゆき『火車』 単行本 ISBN " + hardcoverISBN + "\n\n宮部みゆき『火車』 文庫版 ISBN " + paperbackISBN

	cases := []struct {
		name, question, issue string
		queries, urls         []string
		bodies                map[string]string
		steps                 []researchFollowUpGatewayStep
		answer, quote         string
	}{
		{"film", filmQuestion, filmIssue, []string{filmQuestion, filmQuestion + " " + filmClue}, []string{workURL, interviewURL},
			map[string]string{workURL: "落下の解剖学\n" + filmCredit, interviewURL: filmCredit + "\nQ: What about the final scene?\nA: " + filmQuote},
			[]researchFollowUpGatewayStep{
				researchFollowUpProposals("clue-search", []string{filmIssue, filmClue, filmCredit}, "p000001", filmIssue),
				{"claim_evidence_check", map[string]any{"checks": []map[string]any{{"claim_id": "clue-check", "verdict": "supported", "paragraph_ids": []string{"p000001"}}}}},
				researchFollowUpProposals("answer-1", []string{filmIssue, filmAnswer, filmQuote}, "p000002"),
				researchFollowUpVerification("p000002", 0),
			}, filmAnswer, filmQuote},
		{"linked film", filmQuestion, filmIssue, []string{filmQuestion}, []string{workURL, linkedInterviewURL}, map[string]string{
			workURL:            "<main><p>" + filmCredit + "</p><p><a href=\"" + linkedInterviewURL + "\">" + filmLinkLabel + "</a></p></main>",
			linkedInterviewURL: "<main><p>" + filmCredit + "</p><p>" + filmQuote + "</p></main>",
		}, []researchFollowUpGatewayStep{
			{"document_understanding", map[string]any{
				"claims": []map[string]any{
					{"id": "clue-search", "text": strings.Join([]string{filmIssue, filmClue, filmCredit}, "\n"), "paragraph_ids": []string{"p000001"}},
					{"id": "clue-link", "text": strings.Join([]string{filmIssue, linkedInterviewURL, filmLinkLabel}, "\n"), "paragraph_ids": []string{"p000001"}},
				}, "unresolved": []string{filmIssue}}},
			{"claim_evidence_check", map[string]any{"checks": []map[string]any{
				{"claim_id": "clue-check", "verdict": "supported", "paragraph_ids": []string{"p000001"}},
				{"claim_id": "link-clue-check", "verdict": "supported", "paragraph_ids": []string{"p000001"}},
			}}},
			researchFollowUpProposals("answer-1", []string{filmIssue, filmAnswer, filmQuote}, "p000002"),
			researchFollowUpVerification("p000002", 0),
		}, filmAnswer, filmQuote},
		{"paperback", isbnQuestion, isbnIssue, []string{isbnQuestion}, []string{publisherURL}, map[string]string{publisherURL: publisherText},
			[]researchFollowUpGatewayStep{researchFollowUpProposals("answer-1", []string{isbnIssue, paperbackISBN, paperbackISBN}, "p000002"),
				researchFollowUpVerification("p000002", 0)}, paperbackISBN, paperbackISBN},
		{"hardcover", isbnQuestion, isbnIssue, []string{isbnQuestion}, []string{publisherURL}, map[string]string{publisherURL: publisherText},
			[]researchFollowUpGatewayStep{researchFollowUpProposals("answer-1", []string{isbnIssue, hardcoverISBN, hardcoverISBN}, "p000001"),
				researchFollowUpVerification("p000001", 2)}, "", ""},
		{"hardcover only", isbnQuestion, isbnQuestion, []string{isbnQuestion}, []string{publisherURL},
			map[string]string{publisherURL: "宮部みゆき『火車』 単行本 ISBN " + hardcoverISBN},
			[]researchFollowUpGatewayStep{researchFollowUpProposals("claim_1", []string{hardcoverISBN}, "p000001"),
				researchFollowUpVerification("p000001", 2)}, "", ""},
		{"unverified speech", filmQuestion, filmQuestion, []string{filmQuestion}, []string{workURL},
			map[string]string{workURL: "作品紹介。監督の発言は収録されていない。"},
			[]researchFollowUpGatewayStep{researchFollowUpProposals("claim_1", []string{rejectedSpeech}, "p000001"),
				researchFollowUpVerification("p000001", 3)}, "", ""},
		{"different work", isbnQuestion, isbnIssue, []string{isbnQuestion}, []string{publisherURL},
			map[string]string{publisherURL: "別作品 文庫版 ISBN " + paperbackISBN},
			[]researchFollowUpGatewayStep{researchFollowUpProposals("answer-1", []string{isbnIssue, paperbackISBN, paperbackISBN}, "p000001"),
				researchFollowUpVerification("p000001", 1)}, "", ""},
		{"missing quote", isbnQuestion, isbnIssue, []string{isbnQuestion}, []string{publisherURL}, map[string]string{publisherURL: publisherText},
			[]researchFollowUpGatewayStep{researchFollowUpProposals("answer-1", []string{isbnIssue, "978-4-10-136917-4", "978-4-10-136917-4"}, "p000002"),
				{"query_refine", map[string]string{"query": "missing", "rationale": "The proposed quote was unavailable."}}}, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			browser := &researchFollowUpBrowserFixture{sources: map[string]string{}}
			for index, query := range tc.queries {
				browser.sources[query] = tc.urls[index]
			}
			var fetched []string
			getBody := func(address string) (string, error) {
				fetched = append(fetched, address)
				body, ok := tc.bodies[address]
				if !ok {
					return "", fmt.Errorf("unexpected fixture fetch %s", address)
				}
				return body, nil
			}
			var fetcher coreresearch.Fetcher = publicBodyFixture(func(_ context.Context, req wg.FetchRequest) (wg.FetchResponse, error) {
				body, err := getBody(req.URL)
				if err != nil {
					return wg.FetchResponse{}, err
				}
				return wg.FetchResponse{URL: req.URL, FinalURL: req.URL, Status: "ok", HTTPStatus: 200, ExtractedText: body,
					ExtractedChars: len([]rune(body)), ContentType: "text/plain"}, nil
			})
			if tc.name == "linked film" {
				fetcher = webgatherapp.NewUseCase(researchFollowUpRawFetch(func(address string) (wg.FetchArtifact, error) {
					body, err := getBody(address)
					return wg.FetchArtifact{OriginalURL: address, FinalURL: address, StatusCode: 200, ContentType: "text/html",
						Body: []byte(body), RawBytes: int64(len(body))}, err
				}), webgatherinfra.NewBasicExtractor(), nil)
			}
			steps := make(chan researchFollowUpGatewayStep, len(tc.steps))
			for _, step := range tc.steps {
				steps <- step
			}
			close(steps)
			gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				var wire struct {
					Operation string `json:"operation"`
				}
				step, ok := <-steps
				if req.URL.Path != "/v1/research/analyze" || json.NewDecoder(req.Body).Decode(&wire) != nil || !ok || wire.Operation != step.operation {
					t.Errorf("unexpected Gateway request: %s %+v (expected %+v)", req.URL.Path, wire, step)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				content, err := json.Marshal(step.response)
				if err != nil {
					t.Errorf("marshal fixture response: %v", err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-RenCrow-Research-Profile-Revision", "fixture-r1")
				_ = json.NewEncoder(w).Encode(map[string]any{"id": "chat-1", "object": "chat.completion", "model": "research-analysis-fixture",
					"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": string(content)}, "finish_reason": "stop"}}})
			}))
			t.Cleanup(gateway.Close)
			const google = wg.GoogleBrowserSearchProvider
			cfg := &config.Config{Research: config.ResearchConfig{Enabled: true, ArtifactRoot: t.TempDir(), AnalysisAlias: "research_analysis_local",
				PermittedProviders: []string{google}, PrimaryHosts: []string{"example.org", "interview.example.org"},
				ProviderRetentionAllowedHosts: map[string][]string{google: {"example.org", "interview.example.org"}}}}
			cfg.LLMGateway.Enabled, cfg.LLMGateway.BaseURL = true, gateway.URL
			l1, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "l1.db"))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = l1.Close() })
			search := webgatherapp.NewSearchUseCase(nil, map[string]wg.SearchProvider{google: webgatherinfra.NewGoogleBrowserSearchProvider(browser)})
			engine, store, err := buildResearchEngine(cfg, search, fetcher, l1)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			request, err := toolloop.NormalizeResearchRequest(tc.question, tc.question)
			if err != nil {
				t.Fatal(err)
			}
			envelope := c.Envelope{TaskID: string(core.NewTaskID()), RunID: string(core.NewRunID()), TraceID: string(core.NewTraceID()),
				RequestID: string(core.NewRequestID()), Actor: "mio", DataScope: "user", OwnerID: "user:test", PolicyRevision: engine.PolicyRevision}
			result, err := engine.Run(ctx, envelope, request)
			if err != nil || !slices.Equal(browser.queries, tc.queries) || !slices.Equal(fetched, tc.urls) || len(steps) != 0 {
				t.Fatalf("run inputs: queries=%q fetched=%q pending Gateway=%d result=%+v err=%v", browser.queries, fetched, len(steps), result, err)
			}
			if tc.answer == "" {
				if len(result.Claims) != 0 || !slices.Equal(result.Unresolved, []string{tc.issue}) || result.Status == "succeeded" {
					t.Fatalf("unverified claim escaped: %+v", result)
				}
				record, err := store.Load(ctx, result.RunID)
				if err != nil || record.Analysis == nil || !strings.Contains(record.Analysis.Report, tc.issue) {
					t.Fatalf("saved report omitted requested issue: %+v, %v", record.Analysis, err)
				}
				report := result.Report + "\n" + record.Analysis.Report
				if strings.Contains(report, hardcoverISBN) || strings.Contains(report, rejectedSpeech) || strings.Contains(report, "978-4-10-136917-4") {
					t.Fatalf("saved or returned report leaked an unverified value: %s", report)
				}
				return
			}
			evidenceURL := tc.urls[len(tc.urls)-1]
			if result.Status != "succeeded" || len(result.Claims) != 1 || len(result.Unresolved) != 0 ||
				result.Claims[0].Issue != tc.issue || result.Claims[0].Text != tc.answer || !result.Claims[0].Verified ||
				len(result.Claims[0].Evidence) != 1 || result.Claims[0].Evidence[0].SourceURL != evidenceURL ||
				result.Claims[0].Evidence[0].Excerpt != tc.quote || result.Claims[0].Evidence[0].Revision == "" {
				t.Fatalf("missing verified result: %+v", result)
			}
			if tc.name == "film" && (len(result.SearchPath) != 2 || result.SearchPath[1].Clue == nil ||
				result.SearchPath[1].Clue.Query != filmClue || result.SearchPath[1].Clue.Evidence.SourceURL != workURL ||
				result.Counts.SearchCalls != 2 || result.Counts.FetchAttempts != 2) {
				t.Fatalf("follow-up provenance or cumulative counts missing: %+v", result)
			}
			if tc.name == "linked film" && (len(result.SearchPath) != 2 || result.SearchPath[1].Clue == nil ||
				result.SearchPath[1].Clue.URL != linkedInterviewURL || result.SearchPath[1].Clue.Evidence.Excerpt != filmLinkLabel ||
				result.Counts.SearchCalls != 1 || result.Counts.FetchAttempts != 2) {
				t.Fatalf("direct link did not take priority over query: %+v", result)
			}
		})
	}
}
