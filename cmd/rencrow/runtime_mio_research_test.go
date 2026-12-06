package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/orchestrator"
	coreresearch "github.com/Nyukimin/RenCrow_CORE/internal/application/research"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	webgatherapp "github.com/Nyukimin/RenCrow_CORE/internal/application/webgather"
	domainagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domainexecution "github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	conversationpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation"
	sessionpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/session"
	taskpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/task"
	infrarouting "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/routing"
	webgatherinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/webgather"
	"github.com/Nyukimin/RenCrow_CORE/modules/browseractor"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
	contract "github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/contract"
	"github.com/Nyukimin/RenCrow_Tools/tools/research/research_engine/engine"
)

type failedMioResearchBrowser struct {
	request browseractor.RunRequest
}

func (b *failedMioResearchBrowser) Run(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
	b.request = req
	return browseractor.RunResponse{}, errors.New("first results page is unavailable in fixture")
}

type observedMioResearchRunner struct {
	tool.RunnerV2
	response *tool.ToolResponse
}

type mioResearchOutcomeProvider struct {
	requests []byte
	calls    int
}

type mioResearchConversationOwner struct {
	*conversationpersistence.RealConversationManager
}

// This fixture exercises the durable L1 commit without the Redis follower.
func (mioResearchConversationOwner) ConversationTurnTargets() []conversation.ConversationTurnTarget {
	return nil
}

type observedMioResearchProcessor struct {
	orchestrator.Orchestrator
	done chan error
}

func (p observedMioResearchProcessor) ProcessMessage(ctx context.Context, req orchestrator.ProcessMessageRequest) (orchestrator.ProcessMessageResponse, error) {
	response, err := p.Orchestrator.ProcessMessage(ctx, req)
	p.done <- err
	return response, err
}

func (*mioResearchOutcomeProvider) Name() string { return "mio-research-outcome-fixture" }

func (p *mioResearchOutcomeProvider) Generate(_ context.Context, req llm.GenerateRequest) (llm.GenerateResponse, error) {
	p.calls++
	if req.OnLogicalOutcomeEvent == nil {
		return llm.GenerateResponse{}, errors.New("Mio Research fixture requires the CMD structured stream")
	}
	err := req.OnLogicalOutcomeEvent(llm.LogicalOutcomeEvent{
		Kind: llm.LogicalOutcomeRetrievalRequest, SchemaVersion: 3, Route: "CHAT", RetrievalRequests: p.requests,
	})
	return llm.GenerateResponse{}, err
}

func (r *observedMioResearchRunner) ExecuteV2(ctx context.Context, name string, args map[string]any) (*tool.ToolResponse, error) {
	response, err := r.RunnerV2.ExecuteV2(ctx, name, args)
	r.response = response
	return response, err
}

func TestAuthenticatedCMDMioResearchRecordsAndPublishesFailedTerminal(t *testing.T) {
	const question = "架空著者『北の海』の第2版のISBNを、出版社のページで確認して"
	t.Run("source verification rule", func(t *testing.T) {
		assertAuthenticatedCMDFailedResearch(t, question, question, infrarouting.NewRuleDictionary(), 0)
	})
	t.Run("ordinary film release research rule", func(t *testing.T) {
		const film = "映画『架空映画』の日本公開年を調べて。出典も教えて。"
		assertAuthenticatedCMDFailedResearch(t, film, film, infrarouting.NewRuleDictionary(), 0)
	})
	t.Run("model selected research", func(t *testing.T) {
		assertAuthenticatedCMDFailedResearch(t, question, "架空著者 北の海 第2版 ISBN 出版社", &runtimeClassifierTestRules{}, 1)
	})
}

const (
	mioResearchInterviewQuestion = "映画『落下の解剖学』のラストシーンについて、監督はインタビューでどう説明していますか。発言の出典も示してください。"
	mioResearchFirstURL          = "https://example.org/festival-program"
	mioResearchInterviewURL      = "https://example.org/interview"
	mioResearchClueQuery         = "Justine Triet Roundtable"
	mioResearchFirstText         = "Festival guide: Justine Triet Roundtable."
	mioResearchInterviewText     = "The closing scene keeps the verdict open for the audience."
	mioResearchProgramIssue      = "監督が作品について発言した場"
	mioResearchInterviewIssue    = "監督が説明した最終場面の演出意図"
	mioResearchRemainingIssue    = "監督が続く質疑応答でも最終場面に言及したか"
)

type mioResearchInterviewBrowser struct{ searches []string }

func (b *mioResearchInterviewBrowser) Run(_ context.Context, req browseractor.RunRequest) (browseractor.RunResponse, error) {
	page, err := url.Parse(req.StartURL)
	if err != nil {
		return browseractor.RunResponse{}, err
	}
	query := page.Query().Get("q")
	b.searches = append(b.searches, query)
	var source string
	switch query {
	case mioResearchInterviewQuestion:
		source = mioResearchFirstURL
	case mioResearchInterviewQuestion + " " + mioResearchClueQuery:
		source = mioResearchInterviewURL
	default:
		return browseractor.RunResponse{}, fmt.Errorf("unexpected Research query %q", query)
	}
	return browseractor.RunResponse{
		Status: browseractor.StatusCompleted, FinalURL: req.StartURL,
		Actions: []browseractor.ActionResult{{Type: "capture", Status: browseractor.StatusCompleted,
			Capture: &browseractor.Capture{Kind: "links", SourceURL: req.StartURL, Links: []browseractor.CaptureLink{{URL: source, Title: "Film fixture"}}},
		}},
	}, nil
}

type mioResearchInterviewFetcher struct{ urls []string }

func (f *mioResearchInterviewFetcher) FetchURL(_ context.Context, req modulewebgather.FetchRequest) (modulewebgather.FetchResponse, error) {
	f.urls = append(f.urls, req.URL)
	var body string
	switch req.URL {
	case mioResearchFirstURL:
		body = mioResearchFirstText
	case mioResearchInterviewURL:
		body = mioResearchInterviewText
	default:
		return modulewebgather.FetchResponse{}, fmt.Errorf("unexpected Research fetch %q", req.URL)
	}
	return modulewebgather.FetchResponse{URL: req.URL, FinalURL: req.URL, Status: "ok", HTTPStatus: 200,
		ContentType: "text/plain", ExtractedText: body, ExtractedChars: len([]rune(body))}, nil
}

type mioResearchInterviewAnalysis struct{}

func (mioResearchInterviewAnalysis) Analyze(_ context.Context, input engine.AnalysisRequest) (contract.Analysis, error) {
	if !input.FollowUpEnabled || input.Objective != mioResearchInterviewQuestion || len(input.Collection.Documents) == 0 {
		return contract.Analysis{}, errors.New("expected ordinary Mio's issue-scoped request and collection")
	}
	result := contract.Analysis{SchemaVersion: "rencrow.research.analysis.v1", CollectionHash: input.CollectionHash,
		EngineRevision: "mio-interview-fixture.v1", Coverage: "partial", Calls: 2, Report: "未照合のモデル文章"}
	doc := input.Collection.Documents[len(input.Collection.Documents)-1]
	end := len([]rune(doc.Text))
	evidence := contract.EvidenceRef{DocumentID: doc.ID, ArtifactHash: doc.ExtractedHash, Start: 0, End: end,
		Locator: fmt.Sprintf("characters:0-%d", end), Excerpt: doc.Text}
	if input.AllowFollowUp && input.Previous == nil && doc.FinalURL == mioResearchFirstURL {
		result.Claims = []contract.Claim{{Issue: mioResearchProgramIssue, Text: "監督が座談会に出席した。", Verified: true, Evidence: []contract.EvidenceRef{evidence}}}
		result.Unresolved = []string{mioResearchInterviewIssue, mioResearchRemainingIssue}
		result.FollowUp = &contract.FollowUp{Issue: mioResearchInterviewIssue, Query: mioResearchClueQuery, Evidence: evidence}
		return result, nil
	}
	if !input.AllowFollowUp && input.Previous != nil && doc.FinalURL == mioResearchInterviewURL {
		result.Claims = []contract.Claim{{Issue: mioResearchInterviewIssue, Text: "最終場面の判断を観客に委ねた。", Verified: true, Evidence: []contract.EvidenceRef{evidence}}}
		result.Unresolved = []string{mioResearchRemainingIssue}
		return result, nil
	}
	return contract.Analysis{}, errors.New("expected the original collection and one follow-up document")
}

func TestAuthenticatedCMDMioResearchPublishesFindingsAndRetainsUnresolvedIssue(t *testing.T) {
	browser := &mioResearchInterviewBrowser{}
	fetcher := &mioResearchInterviewFetcher{}
	assertAuthenticatedCMDResearchTerminal(t, mioResearchInterviewQuestion, mioResearchInterviewQuestion, infrarouting.NewRuleDictionary(), 0,
		mioResearchScenario{browser: browser, fetcher: fetcher, analysis: mioResearchInterviewAnalysis{},
			status: "partial", taskStatus: domaintask.StatusFailed, runStatus: domaintask.RunStatusFailed,
			verify: func(t *testing.T, content string, record contract.RunRecord) {
				for _, want := range []string{mioResearchProgramIssue, mioResearchInterviewIssue, mioResearchRemainingIssue,
					mioResearchFirstURL, mioResearchInterviewURL, mioResearchFirstText, mioResearchInterviewText,
					"取得版", "原文箇所", "未解決の論点", "Search termination follow_up_complete"} {
					if !strings.Contains(content, want) {
						t.Errorf("Mio response lacks %q: %s", want, content)
					}
				}
				if strings.Contains(content, "未照合のモデル文章") || len(browser.searches) != 2 || len(fetcher.urls) != 2 ||
					fetcher.urls[0] != mioResearchFirstURL || fetcher.urls[1] != mioResearchInterviewURL {
					t.Fatalf("Mio Research evidence flow: searches=%q fetches=%q response=%s", browser.searches, fetcher.urls, content)
				}
				if len(record.Result.SearchPath) != 2 || record.Result.SearchPath[1].Trigger != "body_clue" ||
					record.Result.SearchPath[1].Clue == nil || record.Result.SearchPath[1].Clue.Query != mioResearchClueQuery ||
					record.Collection == nil || len(record.Collection.Documents) != 2 {
					t.Fatalf("stored Research evidence flow: %+v", record.Result)
				}
				for _, document := range record.Collection.Documents {
					if !strings.Contains(content, document.ExtractedHash) {
						t.Errorf("Mio response lacks acquired version %q for %s", document.ExtractedHash, document.FinalURL)
					}
				}
			},
		})
}

func assertAuthenticatedCMDFailedResearch(t *testing.T, question, query string, dictionary domainagent.RuleDictionary, wantProviderCalls int) {
	t.Helper()
	browser := &failedMioResearchBrowser{}
	assertAuthenticatedCMDResearchTerminal(t, question, query, dictionary, wantProviderCalls, mioResearchScenario{
		browser: browser, fetcher: researchTestFetcher{}, status: "failed", taskStatus: domaintask.StatusFailed, runStatus: domaintask.RunStatusFailed,
		verify: func(t *testing.T, content string, record contract.RunRecord) {
			browserURL, err := url.Parse(browser.request.StartURL)
			if err != nil || browserURL.Query().Get("q") != query ||
				len(record.Result.SearchPath) != 1 || record.Result.SearchPath[0].ProviderID != modulewebgather.GoogleBrowserSearchProvider || record.Result.SearchPath[0].State != "failed" ||
				!strings.Contains(content, "Search termination no_eligible_retry.") {
				t.Fatalf("failed Research lineage: browser URL=%q, search path=%+v, final=%q", browser.request.StartURL, record.Result.SearchPath, content)
			}
		},
	})
}

type mioResearchScenario struct {
	browser interface {
		Run(context.Context, browseractor.RunRequest) (browseractor.RunResponse, error)
	}
	fetcher    coreresearch.Fetcher
	analysis   engine.AnalysisPort
	status     string
	taskStatus domaintask.Status
	runStatus  domaintask.RunStatus
	verify     func(*testing.T, string, contract.RunRecord)
}

func assertAuthenticatedCMDResearchTerminal(t *testing.T, question, query string, dictionary domainagent.RuleDictionary, wantProviderCalls int, scenario mioResearchScenario) {
	t.Helper()
	const (
		token  = "viewer-send-research-owner-token-0123456789"
		google = modulewebgather.GoogleBrowserSearchProvider
	)
	root := t.TempDir()
	tokenPath := filepath.Join(root, "agent-ops.token")
	if err := os.WriteFile(tokenPath, []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{
		WorkspaceDir:  root,
		LocalAgentOps: config.LocalAgentOpsConfig{Enabled: true, AuthTokenFile: tokenPath, UserID: "ren"},
	}
	cfg.Storage.Databases.ConversationL1 = filepath.Join(root, "l1.db")
	deps := newViewerBridgeLegacyAdmissionDependencies(t)
	t.Cleanup(func() { shutdownRuntimeQueue(t, deps.persistenceQueue) })
	taskStore := deps.taskStore.(*taskpersistence.JSONLStore)
	if err := taskStore.SetPersistenceQueue(deps.persistenceQueue); err != nil {
		t.Fatal(err)
	}
	tasks := taskmanager.New(taskStore, taskmanager.DefaultParallelLimits(), taskmanager.WithIDIndex())
	deps.taskManager = tasks
	hub := viewer.NewEventHub(32)
	deps.eventHub, deps.eventRelay.hub = hub, hub
	repo := sessionpersistence.NewJSONSessionRepository(t.TempDir())
	deps.sessionRepository = repo
	toolRuntime := buildToolRuntimeWithCapabilities(tasks, cfg, nil, nil, nil, nil, nil, deps.canonicalEventStore)
	conv := buildConversationRuntime(cfg, primaryLLMProviders{}, toolRuntime.ChatRunnerV2, toolRuntime.WorkerRunnerV2, runtimeStorageOwnerBundle{})
	t.Cleanup(func() { _ = conv.Closer.Close() })
	conversationOwner := new(conversationpersistence.RealConversationManager).WithL1Store(conv.L1Store)
	chatEngine := conversationpersistence.NewRealConversationEngine(mioResearchConversationOwner{conversationOwner}, conversation.DefaultMioPersona()).
		WithPreparedRecallRuntime(conv.PreparedRecallRuntime)
	cfg.Research = config.ResearchConfig{Enabled: true, ArtifactRoot: filepath.Join(root, "research"), PermittedProviders: []string{google}}
	if scenario.analysis != nil {
		cfg.Research.RetentionAllowedHosts = []string{"example.org"}
		cfg.Research.PrimaryHosts = []string{"example.org"}
	}
	cfg.BrowserActor.Enabled = true
	cfg.BrowserActor.AllowedOrigins = []string{webgatherinfra.GoogleBrowserSearchOrigin}
	providers, err := configureResearchSearchProviders(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	providers[google] = webgatherinfra.NewGoogleBrowserSearchProvider(scenario.browser)
	engine, artifacts, err := buildResearchEngine(cfg, webgatherapp.NewSearchUseCase(nil, providers), scenario.fetcher, conv.L1Store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = artifacts.Close() })
	if scenario.analysis != nil {
		engine.Ports.EnableFollowUp = true
		engine.Ports.Analysis = scenario.analysis
	}
	toolRuntime.WorkerRunnerV2.WithResearchEngine(engine).
		WithResearchResultRecorder(&coreresearch.ResultRecorder{Store: artifacts, Tasks: tasks})
	provider := &mioResearchOutcomeProvider{requests: []byte(`[{"source_kind":"research","query":"` + query + `","references":[],"information_needed":"出版社のISBN情報"}]`)}
	mio := domainagent.NewMioAgent(provider, infrarouting.NewLLMClassifier(provider, "fixture"), dictionary, nil, nil, chatEngine)
	orch := orchestrator.NewMessageOrchestrator(repo, mio, nil, nil, nil, nil, nil, nil)
	orch.SetEventListener(deps.eventRelay)
	orch.SetTaskLifecycleManager(tasks)
	worker := &observedMioResearchRunner{RunnerV2: toolRuntime.WorkerRuntimeRunnerV2}
	orch.SetMioRetrievalPort(newRuntimeMioRetrieval(nil, nil).withWebQueries(worker))
	events, _, _, _ := hub.SubscribeForReplayWithControlAndPrivateMioDeltas("ren")
	defer hub.Unsubscribe(events)
	processor := observedMioResearchProcessor{Orchestrator: orch, done: make(chan error, 1)}
	handler := buildViewerBridgeHandlers(cfg, deps, "", ttsEntryRuntime{}, repo).ViewerSendFromOrch(processor)
	request := httptest.NewRequest(http.MethodPost, "/viewer/send", strings.NewReader(`{"message":"`+question+`","to":"mio"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("X-RenCrow-Client", "RenCrow_CMD")
	request.Header.Set("X-RenCrow-Interaction-Profile", "cmd-chat")
	request.RemoteAddr, request.Host = "127.0.0.1:12345", "127.0.0.1:18790"
	attachViewerBridgeTestPresence(t, deps, request)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("authenticated CMD admission status=%d body=%s", response.Code, response.Body.String())
	}
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case data := <-events:
			var event orchestrator.OrchestratorEvent
			if err := json.Unmarshal(data, &event); err != nil {
				t.Fatal(err)
			}
			if event.Type == "viewer.error" {
				if worker.response != nil && worker.response.Error != nil {
					t.Fatalf("authenticated CMD Mio Research error: %s; Worker error: %+v", event.Content, *worker.response.Error)
				}
				t.Fatalf("authenticated CMD Mio Research error: %s; Worker response: %+v", event.Content, worker.response)
			}
			if event.Type != "agent.response" {
				continue
			}
			if !hub.ClaimOwnerScopedLiveEvent("ren", events, data) || event.To != "user" ||
				!strings.Contains(event.Content, "status "+scenario.status+".") {
				t.Fatalf("Mio final did not publish the private Research receipt: %+v", event)
			}
			select {
			case err := <-processor.done:
				if err != nil {
					t.Fatalf("Mio turn finalization failed: %v", err)
				}
			case <-timeout.C:
				t.Fatal("Mio turn did not finalize after private publication")
			}
			task, err := tasks.Get(context.Background(), event.TaskID)
			if err != nil || task.Status != scenario.taskStatus || task.ResearchResult == nil || task.ResearchResult.OwnerID != "ren" ||
				task.ResearchResult.ActorID != "mio" || task.ResearchResult.Status != scenario.status {
				t.Fatalf("Task status=%s, result projection=%+v, error=%v", task.Status, task.ResearchResult, err)
			}
			runs, err := tasks.ListRuns(context.Background(), domaintask.RunFilter{TaskID: event.TaskID})
			if err != nil || len(runs) != 1 || runs[0].RunID != event.RunID || runs[0].Status != scenario.runStatus {
				t.Fatalf("Research Task Run closure = %+v, error=%v", runs, err)
			}
			record, err := artifacts.Load(context.Background(), task.ResearchResult.ResearchRunID)
			if err != nil || record.Request.Query != query || record.Request.Objective != question ||
				record.Envelope.OwnerID != "ren" || record.Envelope.RunID != string(event.RunID) || provider.calls != wantProviderCalls {
				t.Fatalf("Research request lineage: recorded=%+v, search path=%+v, owner load error=%v, provider calls=%d", record.Envelope, record.Result.SearchPath, err, provider.calls)
			}
			scenario.verify(t, event.Content, record)
			return
		case <-timeout.C:
			t.Fatal("authenticated CMD Mio Research produced no final event")
		}
	}
}

func TestRuntimeMioResearchUsesSharedRunAndPreservesStructuredOriginalRequest(t *testing.T) {
	original := `{"schema_version":"rencrow.research.request.v1","mode":"collect","objective":"Collect primary sources about the 2026-11-01 release","query":"explicit structured query","source_kinds":["pypi"],"outputs":{"report":{"required":true,"format":"markdown"},"save":[],"evidence":{"min_documents":1,"min_independent_sources":1,"require_primary_for_material_claims":true}},"limits":{"search_calls":3,"candidates":5,"fetch_attempts":4,"max_documents":3,"deadline_seconds":120,"analysis_calls":2},"cost_profile":"zero_incremental_cost"}`
	address, err := conversation.NewChannelAddress("viewer", "cmd:ren")
	if err != nil {
		t.Fatal(err)
	}
	input, err := conversation.NewTurnInput(modulecore.NewTaskID(), original, address)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := domainexecution.WithIdentity(context.Background(), modulecore.NewTaskID(), modulecore.NewRunID(), modulecore.NewTraceID())
	if err != nil {
		t.Fatal(err)
	}
	userScope, err := tool.NewToolExecutionScope("http-request", tool.ActorKindUser, "ren", "ren", []string{tool.DataScopePublic, tool.DataScopeUser}, tool.AuthenticationSourceHTTP)
	if err != nil {
		t.Fatal(err)
	}
	ctx = tool.WithToolExecutionScope(ctx, userScope)
	ctx, err = tool.DeriveAgentToolExecutionScope(ctx, "mio-research", "mio", "chat", "chat", false)
	if err != nil {
		t.Fatal(err)
	}
	terminal := contract.Result{
		SchemaVersion: contract.ResultSchema, RunID: "run_01a21c1b-cc68-7361-808f-6e7e79d80625", Status: "succeeded",
		Report: "Verified report", Receipts: []contract.Receipt{{Digest: "receipt-digest"}},
		SearchTermination: "evidence_met", VerifiedEvidence: &contract.VerifiedEvidence{Documents: 1, IndependentSources: 1, RequirementsMet: true},
	}
	runner := &mioWebQueryStub{response: tool.NewSuccess(terminal)}
	result, err := newRuntimeMioRetrieval(nil, nil).withWebQueries(runner).Retrieve(ctx, input, domainagent.MioRetrievalRequest{
		SourceKind: domainagent.MioRetrievalSourceResearch, Query: "research release details", References: []string{}, InformationNeeded: "release evidence",
	})
	if err != nil || result.Status != domainagent.MioRetrievalStatusFound || result.Research == nil || result.Research.Status != "succeeded" {
		t.Fatalf("Research terminal = %#v, err=%v", result, err)
	}
	if result.Research.SearchTermination != "evidence_met" || result.Research.Evidence == nil || result.Research.Evidence.Documents != 1 || result.Research.Evidence.IndependentSources != 1 {
		t.Fatalf("Research verified evidence was not projected: %+v", result.Research)
	}
	if len(runner.calls) != 1 || runner.calls[0] != "research.run" {
		t.Fatalf("Research calls = %v, want one research.run", runner.calls)
	}
	request, ok := runner.args[0]["request"].(map[string]any)
	if !ok || request["objective"] != "Collect primary sources about the 2026-11-01 release" || request["mode"] != "collect" || request["query"] != "explicit structured query" {
		t.Fatalf("Research normalizer dropped structured objective or mode: %#v", runner.args[0])
	}
	if _, ok := request["source_kinds"].([]any); !ok {
		t.Fatalf("Research normalizer dropped source kind: %#v", request)
	}
}

func TestRuntimeMioResearchRejectsComplexUnstructuredIntentBeforeRunner(t *testing.T) {
	address, err := conversation.NewChannelAddress("viewer", "cmd:ren")
	if err != nil {
		t.Fatal(err)
	}
	input, err := conversation.NewTurnInput(modulecore.NewTaskID(), "Research the latest release from 2026-11-01", address)
	if err != nil {
		t.Fatal(err)
	}
	ctx := authenticatedMioRetrievalContext(t, "ren")
	runner := &mioWebQueryStub{}
	result, err := newRuntimeMioRetrieval(nil, nil).withWebQueries(runner).Retrieve(ctx, input, domainagent.MioRetrievalRequest{
		SourceKind: domainagent.MioRetrievalSourceResearch, Query: "latest release", References: []string{}, InformationNeeded: "release date",
	})
	if err != nil || result.Status != domainagent.MioRetrievalStatusUnavailable || len(runner.calls) != 0 {
		t.Fatalf("unstructured explicit conditions were silently reduced: result=%#v calls=%v err=%v", result, runner.calls, err)
	}
}

func TestRuntimeMioResearchUsesFocusedQueryForNaturalLanguage(t *testing.T) {
	address, err := conversation.NewChannelAddress("viewer", "cmd:ren")
	if err != nil {
		t.Fatal(err)
	}
	original := "映画『パラサイト 半地下の家族』の制作背景を調べてください"
	input, err := conversation.NewTurnInput(modulecore.NewTaskID(), original, address)
	if err != nil {
		t.Fatal(err)
	}
	runner := &mioWebQueryStub{response: tool.NewSuccess(contract.Result{
		SchemaVersion: contract.ResultSchema, RunID: "run_01a21c1b-cc68-7361-808f-6e7e79d80625", Status: "succeeded",
		SearchPath: []contract.SearchAttempt{{ProviderID: modulewebgather.GoogleCustomSearchProvider, SourceKind: "web", State: "completed"}},
	})}
	result, err := newRuntimeMioRetrieval(nil, nil).withWebQueries(runner).Retrieve(authenticatedMioRetrievalContext(t, "ren"), input, domainagent.MioRetrievalRequest{
		SourceKind: domainagent.MioRetrievalSourceResearch, Query: "パラサイト 半地下の家族 制作背景", References: []string{}, InformationNeeded: "映画情報",
	})
	if err != nil || result.Status != domainagent.MioRetrievalStatusFound || result.Research == nil || !result.Research.GoogleCustomSearchCompleted {
		t.Fatalf("Research result = %#v, err=%v", result, err)
	}
	request, ok := runner.args[0]["request"].(map[string]any)
	if !ok || request["objective"] != original || request["query"] != "パラサイト 半地下の家族 制作背景" {
		t.Fatalf("focused Research query was not applied while preserving objective: %#v", runner.args[0])
	}
}

func TestRuntimeMioResearchKeepsManualSeedAsTypedWaitingReceipt(t *testing.T) {
	address, err := conversation.NewChannelAddress("viewer", "cmd:ren")
	if err != nil {
		t.Fatal(err)
	}
	input, err := conversation.NewTurnInput(modulecore.NewTaskID(), "Research this topic", address)
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := domainexecution.WithIdentity(context.Background(), modulecore.NewTaskID(), modulecore.NewRunID(), modulecore.NewTraceID())
	if err != nil {
		t.Fatal(err)
	}
	userScope, err := tool.NewToolExecutionScope("http-request", tool.ActorKindUser, "ren", "ren", []string{tool.DataScopePublic, tool.DataScopeUser}, tool.AuthenticationSourceHTTP)
	if err != nil {
		t.Fatal(err)
	}
	ctx = tool.WithToolExecutionScope(ctx, userScope)
	ctx, err = tool.DeriveAgentToolExecutionScope(ctx, "mio-research", "mio", "chat", "chat", false)
	if err != nil {
		t.Fatal(err)
	}
	runner := &mioWebQueryStub{response: tool.NewSuccess(contract.Result{
		SchemaVersion: contract.ResultSchema, RunID: "run_01a21c1b-cc68-7361-808f-6e7e79d80625", Status: "waiting_input", Missing: []string{"manual_seed"},
	})}
	result, err := newRuntimeMioRetrieval(nil, nil).withWebQueries(runner).Retrieve(ctx, input, domainagent.MioRetrievalRequest{
		SourceKind: domainagent.MioRetrievalSourceResearch, Query: "research request", References: []string{}, InformationNeeded: "await manual seed",
	})
	if err != nil || result.Research == nil || result.Research.Status != "waiting_input" || len(result.Research.Missing) != 1 || result.Research.Missing[0] != "manual_seed" {
		t.Fatalf("waiting_input was lost or rewritten: result=%#v err=%v", result, err)
	}
}
