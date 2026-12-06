package research

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	c "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
)

func TestHTTPAnalysisFollowUpGroundsFilmClueAndVerifiesInterview(t *testing.T) {
	const (
		objective  = "映画『落下の解剖学』のラストシーンについて、監督はインタビューでどう説明していますか。発言の出典も示してください。"
		issue      = "監督がインタビューで説明したラストシーンの意図"
		credits    = "Anatomie d’une chute Justine Triet"
		creditLine = "Anatomie d’une chute\n\nréalisation : Justine Triet"
		quote      = "The ending leaves space for the audience to decide."
		answer     = "観客が判断できる余地を残したと説明した。"
	)
	page := followUpFixtureDocument("work", "https://film.example/work", "落下の解剖学\n"+creditLine)
	interview := followUpFixtureDocument("interview", "https://interview.example/triet", strings.ReplaceAll(creditLine, "\n", " ")+"\nQ: The ending?\nA: "+quote)
	request := testAnalysisRequest()
	request.Objective, request.FollowUpEnabled, request.AllowFollowUp = objective, true, true
	request.Collection.Documents = []c.Document{page}

	first := documentUnderstandingOutput{
		Claims:     []modelClaim{{ID: "clue-search", Text: strings.Join([]string{issue, credits, creditLine}, "\n"), ParagraphIDs: []string{"p000001", "p000002"}}},
		Unresolved: []string{issue},
	}
	port, calls := followUpFixtureGateway(t, first, []modelClaimCheck{{ClaimID: "clue-check", Verdict: "supported", ParagraphIDs: []string{"p000001", "p000002"}}}, nil)
	initial, err := port.Analyze(context.Background(), request)
	if err != nil || *calls != 2 || initial.Coverage != "partial" || initial.FollowUp == nil || initial.FollowUp.Query != credits ||
		initial.FollowUp.Evidence.Excerpt != creditLine || initial.FollowUp.Evidence.DocumentID != page.ID || len(initial.Claims) != 0 {
		t.Fatalf("film page assessment = %+v, %v (calls=%d)", initial, err, *calls)
	}

	request.Previous, request.AllowFollowUp = &initial, false
	request.Collection.Documents = append(request.Collection.Documents, interview)
	final := documentUnderstandingOutput{
		Claims:     []modelClaim{{ID: "answer-1", Text: strings.Join([]string{issue, answer, quote}, "\n"), ParagraphIDs: []string{"p000003"}}},
		Unresolved: []string{},
	}
	port, calls = followUpFixtureGateway(t, final, supportedFollowUpAnswer("p000003"), func(input claimCheckInput) {
		if len(input.Paragraphs) != 3 || input.Paragraphs[2].SourceURL != interview.FinalURL ||
			!strings.Contains(input.Question, "監督はインタビューでどう説明していますか") {
			t.Errorf("verifier lost interview provenance or objective: %+v", input)
		}
	})
	result, err := port.Analyze(context.Background(), request)
	if err != nil || *calls != 2 || result.Coverage != "complete" || len(result.Claims) != 1 || result.FollowUp != nil {
		t.Fatalf("interview assessment = %+v, %v (calls=%d)", result, err, *calls)
	}
	claim := result.Claims[0]
	if claim.Issue != issue || claim.Text != answer || !claim.Verified || len(claim.Evidence) != 1 {
		t.Fatalf("interview claim = %+v", claim)
	}
	ref := claim.Evidence[0]
	if ref.DocumentID != interview.ID || ref.ArtifactHash != interview.ExtractedHash || ref.Excerpt != quote ||
		string([]rune(interview.Text)[ref.Start:ref.End]) != quote {
		t.Fatalf("quote reference = %+v", ref)
	}
}

func TestHTTPAnalysisFollowUpRequiresExactQuoteWorkEditionAndAssertion(t *testing.T) {
	const issue = "宮部みゆき『火車』の文庫版ISBN"
	const answer = "文庫版のISBNは978-4-10-136918-1。"
	const isbn = "978-4-10-136918-1"
	cases := []struct {
		name, text, quote string
		failedCheck       int
		wantClaim         bool
	}{
		{"paperback", "宮部みゆき『火車』 文庫版 ISBN " + isbn, isbn, 0, true},
		{"other edition", "宮部みゆき『火車』 単行本 ISBN " + isbn, isbn, 2, false},
		{"other work", "別作品 文庫版 ISBN " + isbn, isbn, 1, false},
		{"real quote, different claim", "宮部みゆき『火車』 文庫版 発売日は1月18日", "発売日は1月18日", 3, false},
		{"fabricated quote", "宮部みゆき『火車』 文庫版 ISBN 978-4-10-136917-4", isbn, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := testAnalysisRequest()
			request.Objective, request.FollowUpEnabled = issue+"を出版社で確認して。", true
			request.Collection.Documents = []c.Document{followUpFixtureDocument("publisher", "https://publisher.example/product", tc.text)}
			proposals := documentUnderstandingOutput{
				Claims:     []modelClaim{{ID: "answer-1", Text: strings.Join([]string{issue, answer, tc.quote}, "\n"), ParagraphIDs: []string{"p000001"}}},
				Unresolved: []string{},
			}
			checks := supportedFollowUpAnswer("p000001")
			if tc.failedCheck != 0 {
				checks[tc.failedCheck-1].Verdict = "contradicted"
			}
			port, calls := followUpFixtureGateway(t, proposals, checks, func(input claimCheckInput) {
				if len(input.Claims) != 3 || !strings.Contains(input.Claims[0].Text, "same work") ||
					!strings.Contains(input.Claims[1].Text, "exact requested edition") ||
					!strings.Contains(input.Claims[2].Text, "directly supports") {
					t.Errorf("verifier did not separately check work, edition and assertion: %+v", input.Claims)
				}
			})
			got, err := port.Analyze(context.Background(), request)
			if err != nil {
				t.Fatal(err)
			}
			if tc.wantClaim {
				if got.Coverage != "complete" || len(got.Claims) != 1 || len(got.Unresolved) != 0 {
					t.Fatalf("paperback result = %+v", got)
				}
			} else if got.Coverage != "partial" || len(got.Claims) != 0 || !reflect.DeepEqual(got.Unresolved, []string{issue}) {
				t.Fatalf("unsupported result = %+v", got)
			}
			if tc.name == "fabricated quote" && *calls != 1 {
				t.Fatalf("fabricated quote reached semantic verifier, calls=%d", *calls)
			}
		})
	}
}

func TestHTTPAnalysisFollowUpRequiresAcquiredBodyLink(t *testing.T) {
	const issue = "監督インタビュー"
	const link = "https://film.example/interview"
	const label = "監督インタビューを読む"
	first := documentUnderstandingOutput{
		Claims:     []modelClaim{{ID: "clue-link", Text: strings.Join([]string{issue, link, label}, "\n"), ParagraphIDs: []string{"p000001"}}},
		Unresolved: []string{issue},
	}
	request := testAnalysisRequest()
	request.FollowUpEnabled, request.AllowFollowUp = true, true
	request.Collection.Documents = []c.Document{followUpFixtureDocument("work", "https://film.example/work", label)}
	port, calls := followUpFixtureGateway(t, first, []modelClaimCheck{{ClaimID: "link-clue-check", Verdict: "supported", ParagraphIDs: []string{"p000001"}}}, nil)
	without, err := port.Analyze(context.Background(), request)
	if err != nil || *calls != 1 || without.FollowUp != nil {
		t.Fatalf("unobserved link accepted: %+v, %v", without, err)
	}
	request.BodyLinks = map[string]string{"work": link}
	port, calls = followUpFixtureGateway(t, first, []modelClaimCheck{{ClaimID: "link-clue-check", Verdict: "supported", ParagraphIDs: []string{"p000001"}}}, nil)
	with, err := port.Analyze(context.Background(), request)
	if err != nil || *calls != 2 || with.FollowUp == nil || with.FollowUp.URL != link || with.FollowUp.Evidence.Excerpt != label {
		t.Fatalf("body link not carried into follow-up: %+v, %v", with, err)
	}
}

func TestHTTPAnalysisFollowUpRejectsBorrowedEditionEvidence(t *testing.T) {
	const issue = "火車の文庫版ISBN"
	const hardcoverISBN = "978-4-10-602601-0"
	request := testAnalysisRequest()
	request.Objective, request.FollowUpEnabled = issue+"を確認して。", true
	request.Collection.Documents = []c.Document{followUpFixtureDocument("publisher", "https://publisher.example/work",
		"火車 単行本 ISBN "+hardcoverISBN+"\n\n火車 文庫版 ISBN 978-4-10-136918-1")}
	proposals := documentUnderstandingOutput{
		Claims:     []modelClaim{{ID: "answer-1", Text: strings.Join([]string{issue, hardcoverISBN, hardcoverISBN}, "\n"), ParagraphIDs: []string{"p000001"}}},
		Unresolved: []string{},
	}
	checks := supportedFollowUpAnswer("p000001")
	checks[1].ParagraphIDs = []string{"p000002"}
	port, _ := followUpFixtureGateway(t, proposals, checks, nil)
	result, err := port.Analyze(context.Background(), request)
	if err != nil || result.Coverage != "partial" || len(result.Claims) != 0 || !reflect.DeepEqual(result.Unresolved, []string{issue}) {
		t.Fatalf("different edition's paragraph verified the quote: %+v, %v", result, err)
	}
}

func TestHTTPAnalysisFollowUpKeepsIssuesBeyondVerificationCapacity(t *testing.T) {
	request := testAnalysisRequest()
	request.Objective = "火車の著者、版元、文庫版のISBNの3点を確認して。"
	request.FollowUpEnabled = true
	request.Collection.Documents = []c.Document{followUpFixtureDocument("publisher", "https://publisher.example/work", "火車 宮部みゆき 新潮社")}
	proposals := documentUnderstandingOutput{
		Claims: []modelClaim{
			{ID: "answer-1", Text: "火車の著者\n宮部みゆき\n宮部みゆき", ParagraphIDs: []string{"p000001"}},
			{ID: "answer-2", Text: "火車の版元\n新潮社\n新潮社", ParagraphIDs: []string{"p000001"}},
		},
		Unresolved: []string{"火車の文庫版ISBN"},
	}
	checks := supportedFollowUpAnswer("p000001")
	for _, check := range supportedFollowUpAnswer("p000001") {
		check.ClaimID = strings.Replace(check.ClaimID, "answer-1-", "answer-2-", 1)
		checks = append(checks, check)
	}
	port, _ := followUpFixtureGateway(t, proposals, checks, nil)
	result, err := port.Analyze(context.Background(), request)
	if err != nil || result.Coverage != "partial" || len(result.Claims) != 2 || !reflect.DeepEqual(result.Unresolved, proposals.Unresolved) {
		t.Fatalf("three-issue result = %+v, %v", result, err)
	}
}

func TestHTTPAnalysisFollowUpFindsShortLiteralExcerptForPlainClaim(t *testing.T) {
	const answer = "文庫版のISBNは978-4-10-136918-1。"
	const quote = "火車 文庫版 ISBN 978-4-10-136918-1。"
	request := testAnalysisRequest()
	request.Objective, request.FollowUpEnabled = "火車の文庫版のISBNを確認して。", true
	request.Collection.Documents = []c.Document{followUpFixtureDocument("publisher", "https://publisher.example/work",
		strings.Repeat("作品の紹介です。", 80)+quote+strings.Repeat("関連のない参考情報。", 80))}
	proposals := documentUnderstandingOutput{
		Claims:     []modelClaim{{ID: "claim_1", Text: answer, ParagraphIDs: []string{"p000001"}}},
		Unresolved: []string{},
	}
	port, _ := followUpFixtureGateway(t, proposals, supportedFollowUpAnswer("p000001"), nil)
	result, err := port.Analyze(context.Background(), request)
	if err != nil || len(result.Claims) != 1 || len(result.Claims[0].Evidence) != 1 || result.Claims[0].Evidence[0].Excerpt != quote {
		t.Fatalf("plain claim did not produce a short exact excerpt: %+v, %v", result, err)
	}
}

func TestHTTPAnalysisFollowUpKeepsIssueIndependentOfPriorSourceStatus(t *testing.T) {
	const issue = "監督がラストシーンをどう説明したか"
	request := testAnalysisRequest()
	request.FollowUpEnabled = true
	proposals := documentUnderstandingOutput{
		Claims:     []modelClaim{},
		Unresolved: []string{issue + "：段落 p000001 には説明の本文がない。", "版: 文庫"},
	}
	port, _ := followUpFixtureGateway(t, proposals, nil, nil)
	result, err := port.Analyze(context.Background(), request)
	if err != nil || !reflect.DeepEqual(result.Unresolved, []string{issue, "版: 文庫"}) {
		t.Fatalf("source status changed the issue identity: %+v, %v", result, err)
	}
}

func TestHTTPAnalysisFollowUpKeepsKnownIssueWhenPlainClaimHasNoExcerpt(t *testing.T) {
	const issue = "監督がラストシーンをどう説明したか"
	const rejected = "監督は答えを『秘密の決め台詞』と述べた。"
	request := testAnalysisRequest()
	request.Objective = "映画のラストと、公開年を確認して。"
	request.FollowUpEnabled = true
	request.Previous = &c.Analysis{Unresolved: []string{issue}}
	request.Collection.Documents = []c.Document{followUpFixtureDocument("work", "https://film.example/work", strings.Repeat("abcdefg", 50))}
	proposals := documentUnderstandingOutput{
		Claims:     []modelClaim{{ID: "claim_1", Text: rejected, ParagraphIDs: []string{"p000001"}}},
		Unresolved: []string{},
	}
	port, calls := followUpFixtureGateway(t, proposals, nil, nil)
	result, err := port.Analyze(context.Background(), request)
	if err != nil || *calls != 1 || len(result.Claims) != 0 || !reflect.DeepEqual(result.Unresolved, []string{issue}) {
		t.Fatalf("unverified plain claim replaced the known issue: %+v, %v", result, err)
	}
}

func followUpFixtureDocument(id, url, body string) c.Document {
	return c.Document{ID: id, Complete: true, SourceKind: "web", SourceRef: url, OriginalURL: url, FinalURL: url,
		Text: body, ExtractedHash: digestBytes([]byte(body))}
}

func supportedFollowUpAnswer(id string) []modelClaimCheck {
	return []modelClaimCheck{
		{ClaimID: "answer-1-check-1", Verdict: "supported", ParagraphIDs: []string{id}},
		{ClaimID: "answer-1-check-2", Verdict: "supported", ParagraphIDs: []string{id}},
		{ClaimID: "answer-1-check-3", Verdict: "supported", ParagraphIDs: []string{id}},
	}
}

func followUpFixtureGateway(t *testing.T, proposals documentUnderstandingOutput, checks []modelClaimCheck, inspect func(claimCheckInput)) (*HTTPAnalysisPort, *int) {
	t.Helper()
	calls := new(int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		var request struct {
			Operation string          `json:"operation"`
			Input     json.RawMessage `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode Gateway request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var response any
		switch request.Operation {
		case "document_understanding":
			response = proposals
		case "claim_evidence_check":
			if inspect != nil {
				var input claimCheckInput
				if err := json.Unmarshal(request.Input, &input); err != nil {
					t.Errorf("decode verifier input: %v", err)
				}
				inspect(input)
			}
			response = claimCheckOutput{Checks: checks}
		default:
			t.Errorf("unexpected Gateway operation %q", request.Operation)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		payload, err := json.Marshal(response)
		if err != nil {
			t.Errorf("encode Gateway response: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		writeAnalysisChatResponse(t, w, string(payload))
	}))
	t.Cleanup(server.Close)
	return newTestAnalysisPort(t, server.URL, nil), calls
}
