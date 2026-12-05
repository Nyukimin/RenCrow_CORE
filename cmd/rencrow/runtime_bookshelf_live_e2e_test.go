package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	bookshelfapp "github.com/Nyukimin/RenCrow_CORE/internal/application/bookshelf"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/orchestrator"
	domainconversation "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	domainrouting "github.com/Nyukimin/RenCrow_CORE/internal/domain/routing"
	domaintool "github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	conversationpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation"
	sessionpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/session"
	infrarouting "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/routing"
	toolsinfra "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/tools"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

const (
	bookshelfLiveOptInEnv     = "RENCROW_BOOKSHELF_LIVE"
	bookshelfLiveWorkspaceEnv = "RENCROW_BOOKSHELF_WORKSPACE"
	bookshelfLiveBookTitle    = "注文の多い料理店"
	bookshelfLiveBookAuthor   = "宮沢 賢治"
	bookshelfLiveSourceHash   = "bdcd423d8e0702fa49d9e9a14d9d2e7970e4e4dec87692ad1fab4e41d8ed88a7"
)

type bookshelfLiveObservedProvider struct {
	inner    llm.LLMProvider
	mu       sync.Mutex
	requests []llm.GenerateRequest
}

func (p *bookshelfLiveObservedProvider) Generate(ctx context.Context, request llm.GenerateRequest) (llm.GenerateResponse, error) {
	copyRequest := request
	copyRequest.Messages = append([]llm.Message(nil), request.Messages...)
	p.mu.Lock()
	p.requests = append(p.requests, copyRequest)
	p.mu.Unlock()
	return p.inner.Generate(ctx, request)
}

func (p *bookshelfLiveObservedProvider) Name() string { return p.inner.Name() }

func (p *bookshelfLiveObservedProvider) snapshotRequests() []llm.GenerateRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]llm.GenerateRequest(nil), p.requests...)
}

func (p *bookshelfLiveObservedProvider) takeRequests() []llm.GenerateRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	requests := append([]llm.GenerateRequest(nil), p.requests...)
	p.requests = nil
	return requests
}

type bookshelfLiveChatEvidence struct {
	Agent               string   `json:"agent"`
	SessionID           string   `json:"session_id"`
	Route               string   `json:"route"`
	Prompt              string   `json:"prompt"`
	Response            string   `json:"response"`
	ProviderRequests    int      `json:"provider_requests"`
	RecallEvidence      []string `json:"recall_evidence"`
	PromptMemoryMatches []string `json:"prompt_memory_matches,omitempty"`
}

type bookshelfLiveEvidence struct {
	StartedAt    time.Time `json:"started_at"`
	CompletedAt  time.Time `json:"completed_at"`
	SourceSHA256 string    `json:"source_sha256"`
	Provider     string    `json:"provider"`
	Book         struct {
		WorkID          string   `json:"work_id"`
		Title           string   `json:"title"`
		Author          string   `json:"author"`
		EditionID       string   `json:"edition_id"`
		Kind            string   `json:"kind"`
		Digest          string   `json:"digest"`
		ReadingUnits    int      `json:"reading_units"`
		CompletedCursor int      `json:"completed_cursor"`
		Status          string   `json:"status"`
		ReflectionCount int      `json:"reflection_count"`
		Reflections     []string `json:"reflections,omitempty"`
	} `json:"book"`
	Reader                bookshelfLiveChatEvidence  `json:"reader_recall"`
	Unread                bookshelfLiveChatEvidence  `json:"unread_agent_recall"`
	Public                bookshelfLiveChatEvidence  `json:"public_scope_no_private_recall"`
	ReaderStateBefore     bookshelfLiveStateEvidence `json:"reader_state_before_recall"`
	ReaderStateAfter      bookshelfLiveStateEvidence `json:"reader_state_after_recall"`
	UnreadStateBefore     bookshelfLiveStateEvidence `json:"unread_state_before_recall"`
	UnreadStateAfter      bookshelfLiveStateEvidence `json:"unread_state_after_recall"`
	PreparedRecallOwner   string                     `json:"prepared_recall_owner,omitempty"`
	PreparedRecallScope   string                     `json:"prepared_recall_scope,omitempty"`
	PreparedRecallVersion string                     `json:"prepared_recall_version,omitempty"`
}

type bookshelfLiveStateEvidence struct {
	Status      string `json:"status"`
	Cursor      int    `json:"cursor"`
	Reflections int    `json:"reflections"`
}

type bookshelfLiveReadingSnapshot struct {
	WorkID            string                     `json:"work_id"`
	EditionID         string                     `json:"edition_id"`
	SourceSHA256      string                     `json:"source_sha256"`
	ReaderStateBefore bookshelfLiveStateEvidence `json:"reader_state_before"`
	ReaderStateAfter  bookshelfLiveStateEvidence `json:"reader_state_after"`
	UnreadStateBefore bookshelfLiveStateEvidence `json:"unread_state_before"`
	UnreadStateAfter  bookshelfLiveStateEvidence `json:"unread_state_after"`
}

// TestLiveBookshelfRecallAcrossSessions exercises the actual book reader and
// normal CHAT entry against the configured RenCrow LLM Gateway. Every CORE
// database and bookshelf file is rooted under a new temporary workspace; the
// only external dependency is the configured local LLM Gateway.
func TestLiveBookshelfRecallAcrossSessions(t *testing.T) {
	if os.Getenv(bookshelfLiveOptInEnv) != "1" {
		t.Skipf("set %s=1 with RENCROW_CONFIG to run against the configured local LLM Gateway", bookshelfLiveOptInEnv)
	}

	startedAt := time.Now().UTC()
	evidence := &bookshelfLiveEvidence{StartedAt: startedAt}
	t.Cleanup(func() {
		evidence.CompletedAt = time.Now().UTC()
		path, err := writeBookshelfLiveEvidence(evidence)
		if err != nil {
			t.Errorf("write bookshelf live E2E evidence: %v", err)
			return
		}
		t.Logf("bookshelf live E2E evidence: %s", path)
	})

	cfgPath := strings.TrimSpace(os.Getenv("RENCROW_CONFIG"))
	if cfgPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatalf("resolve home for live config: %v", err)
		}
		cfgPath = filepath.Join(home, ".rencrow", "config.yaml")
	}
	cfg, err := config.LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("load existing RenCrow LLM config without printing credentials: %v", err)
	}
	if err := requireLoopbackLLMGateway(cfg.LLMGateway.BaseURL); err != nil {
		t.Fatal(err)
	}

	workspace := bookshelfLiveWorkspace(t)
	cfg.WorkspaceDir = workspace
	redisURL, vectorDBURL := startBookshelfLiveBackends(t, workspace)
	cfg.Conversation.Enabled = true
	cfg.Conversation.RedisURL = redisURL
	cfg.Conversation.VectorDBURL = vectorDBURL
	disabledProfilePromotion := false
	cfg.Conversation.ProfilePromotionEnabled = &disabledProfilePromotion
	cfg.Storage.Databases.ConversationL1 = filepath.Join(workspace, "databases", "conversation-l1.db")
	cfg.Storage.Databases.ConversationArchive = filepath.Join(workspace, "databases", "conversation-archive.db")
	cfg.Storage.Databases.MovieCatalog = ""
	cfg.Storage.Databases.HobbyGraph = ""
	cfg.Storage.Memory.RawSourceDir = ""
	cfg.Storage.Memory.ColdExportDir = ""
	if cfg.Prompts == nil {
		t.Fatal("loaded RenCrow prompts are unavailable")
	}

	providers := buildPrimaryLLMProviders(cfg, nil)
	readerProvider := &bookshelfLiveObservedProvider{inner: providers.Chat}
	unreadProvider := &bookshelfLiveObservedProvider{inner: providers.ChatWorker}
	toolRunner := toolsinfra.NewToolRunner(toolsinfra.ToolRunnerConfig{DisableToolHarness: true})
	conversationRuntime := buildConversationRuntime(cfg, providers, toolRunner, toolRunner, runtimeStorageOwnerBundle{})
	if conversationRuntime.L1Store == nil || conversationRuntime.Engine == nil {
		t.Fatal("isolated L1 conversation runtime was not constructed")
	}
	closeConversationRuntimeOnCleanup(t, conversationRuntime)
	bookRuntime, err := newBookReadingRuntime(cfg, conversationRuntime.Manager)
	if err != nil {
		t.Fatalf("construct isolated bookshelf runtime: %v", err)
	}
	bookRuntime.ownerID = conversationRuntimeUserID(cfg)

	edition, err := bookRuntime.library.ImportAozoraStandard(t.Context())
	if err != nil {
		t.Fatalf("load bundled standard edition through bookshelf API: %v", err)
	}
	evidence.Provider = readerProvider.Name()
	evidence.Book.WorkID = edition.Work.ID
	evidence.Book.Title = edition.Work.Title
	evidence.Book.Author = edition.Work.Author
	evidence.Book.EditionID = edition.ID
	evidence.Book.Kind = string(edition.Kind)
	evidence.Book.Digest = edition.Digest
	evidence.Book.ReadingUnits = len(edition.Units)
	if edition.Work.Title != bookshelfLiveBookTitle || edition.Work.Author != bookshelfLiveBookAuthor {
		t.Fatalf("bundled work metadata = %q / %q, want %q / %q", edition.Work.Title, edition.Work.Author, bookshelfLiveBookTitle, bookshelfLiveBookAuthor)
	}
	if len(edition.Units) == 0 {
		t.Fatal("bundled edition has no readable units")
	}
	initialReaderStates, err := bookRuntime.library.List(t.Context(), "mio")
	if err != nil {
		t.Fatalf("read initial Mio bookshelf state: %v", err)
	}
	initialUnreadStates, err := bookRuntime.library.List(t.Context(), "shiro")
	if err != nil {
		t.Fatalf("read initial Shiro bookshelf state: %v", err)
	}
	evidence.ReaderStateBefore = bookshelfLiveStateForEdition(initialReaderStates, edition.ID)
	evidence.UnreadStateBefore = bookshelfLiveStateForEdition(initialUnreadStates, edition.ID)
	if strings.TrimSpace(strings.ToLower(edition.Digest)) != bookshelfLiveSourceHash {
		t.Fatalf("bundled edition digest %s does not match supplied source checksum %s", edition.Digest, bookshelfLiveSourceHash)
	}
	evidence.SourceSHA256 = edition.Digest
	readingSnapshotPath := filepath.Join(workspace, "bookshelf-live-reading-state.json")
	readingSnapshot, err := readBookshelfLiveReadingSnapshot(readingSnapshotPath)
	if err != nil {
		t.Fatalf("load isolated prior reading-state snapshot: %v", err)
	}
	if readingSnapshot != nil {
		if readingSnapshot.WorkID != edition.Work.ID || readingSnapshot.EditionID != edition.ID || readingSnapshot.SourceSHA256 != edition.Digest {
			t.Fatalf("persisted reading-state snapshot does not match imported work/edition/source")
		}
		evidence.ReaderStateBefore = readingSnapshot.ReaderStateBefore
		evidence.ReaderStateAfter = readingSnapshot.ReaderStateAfter
		evidence.UnreadStateBefore = readingSnapshot.UnreadStateBefore
		evidence.UnreadStateAfter = readingSnapshot.UnreadStateAfter
	}

	agents := buildAgentRuntime(
		cfg,
		readerProvider,
		unreadProvider,
		providers.Worker,
		providers.Heavy,
		providers.Wild,
		nil,
		infrarouting.NewRuleDictionary(),
		nil,
		nil,
		nil,
		conversationRuntime.Engine,
		nil,
		conversationRuntime.Manager,
		conversationRuntime.UserMemoryStore,
		nil,
		nil,
		nil,
	)
	if agents.Mio == nil || agents.ShiroChat == nil {
		t.Fatal("normal Mio and Shiro chat agents were not constructed")
	}

	clock := time.Now().In(time.FixedZone("JST", 9*60*60))
	routine, taskManager := newDaytimeRoutineRuntime(t, &clock, "living")
	routine.bookReading = bookRuntime
	routine.workers = agentRoutineWorkers(agents.Mio, agents.ShiroChat, nil, nil)
	readerID := "mio"
	maxRuns := len(edition.Units) + 3
	completed := false
	for runIndex := 0; runIndex < maxRuns; runIndex++ {
		states, listErr := bookRuntime.library.List(t.Context(), readerID)
		if listErr != nil {
			t.Fatalf("read Mio bookshelf progress before unit %d: %v", runIndex+1, listErr)
		}
		for _, state := range states {
			if state.Edition.ID == edition.ID && state.Status == "completed" && state.Cursor == len(edition.Units) {
				evidence.Book.CompletedCursor = state.Cursor
				evidence.Book.ReflectionCount = len(state.Reflections)
				for _, reflection := range state.Reflections {
					evidence.Book.Reflections = append(evidence.Book.Reflections, reflection.Text)
				}
				evidence.Book.Status = state.Status
				completed = true
				break
			}
		}
		if completed {
			break
		}
		work, found, workErr := routine.localReadingActivityWork(t.Context(), readerID, clock)
		if workErr != nil {
			t.Fatalf("select Mio reading work at unit %d: %v", runIndex+1, workErr)
		}
		if !found || work.Run == nil {
			t.Fatalf("Mio reading work unavailable before edition completion at unit %d (states=%d)", runIndex+1, len(states))
		}
		if err := work.Run(t.Context(), nil); err != nil {
			t.Fatalf("execute actual Mio reading unit %d/%d: %v", runIndex+1, len(edition.Units), err)
		}
	}
	if !completed {
		states, _ := bookRuntime.library.List(t.Context(), readerID)
		t.Fatalf("Mio did not finish the entire edition within %d unit runs: %+v", maxRuns, states)
	}
	if evidence.Book.ReflectionCount != len(edition.Units) {
		t.Fatalf("completed reflection count=%d, want one attributed note for each of %d reading units", evidence.Book.ReflectionCount, len(edition.Units))
	}
	if err := assertUnreadAgentHasNoBookshelfProgress(t.Context(), bookRuntime, edition.ID, "shiro"); err != nil {
		t.Fatal(err)
	}
	afterReaderStates, err := bookRuntime.library.List(t.Context(), "mio")
	if err != nil {
		t.Fatalf("read completed Mio bookshelf state: %v", err)
	}
	afterUnreadStates, err := bookRuntime.library.List(t.Context(), "shiro")
	if err != nil {
		t.Fatalf("read Shiro bookshelf state before recall: %v", err)
	}
	currentReaderState := bookshelfLiveStateForEdition(afterReaderStates, edition.ID)
	currentUnreadState := bookshelfLiveStateForEdition(afterUnreadStates, edition.ID)
	if readingSnapshot == nil {
		evidence.ReaderStateAfter = currentReaderState
		evidence.UnreadStateAfter = currentUnreadState
		readingSnapshot = &bookshelfLiveReadingSnapshot{
			WorkID: edition.Work.ID, EditionID: edition.ID, SourceSHA256: edition.Digest,
			ReaderStateBefore: evidence.ReaderStateBefore, ReaderStateAfter: evidence.ReaderStateAfter,
			UnreadStateBefore: evidence.UnreadStateBefore, UnreadStateAfter: evidence.UnreadStateAfter,
		}
		if err := writeBookshelfLiveReadingSnapshot(readingSnapshotPath, readingSnapshot); err != nil {
			t.Fatalf("persist initial and completed bookshelf states for restart evidence: %v", err)
		}
	} else if currentReaderState.Status != readingSnapshot.ReaderStateAfter.Status || currentReaderState.Cursor != readingSnapshot.ReaderStateAfter.Cursor || currentReaderState.Reflections != readingSnapshot.ReaderStateAfter.Reflections ||
		currentUnreadState.Status != readingSnapshot.UnreadStateAfter.Status || currentUnreadState.Cursor != readingSnapshot.UnreadStateAfter.Cursor || currentUnreadState.Reflections != readingSnapshot.UnreadStateAfter.Reflections {
		t.Fatalf("restarted bookshelf state differs from persisted reading run: reader=%+v unread=%+v", currentReaderState, currentUnreadState)
	}
	if err := waitBookshelfPreparedRecall(t.Context(), conversationRuntime.PreparedRecallRuntime, conversationRuntimeUserID(cfg)); err != nil {
		t.Fatalf("wait for owner-scoped prepared recall projection after book recording: %v", err)
	}
	if capability, ok := conversationRuntime.PreparedRecallRuntime.CurrentCapability(); ok {
		evidence.PreparedRecallOwner = capability.OwnerID()
		evidence.PreparedRecallScope = capability.UserScope()
		evidence.PreparedRecallVersion = capability.SourceVersion()
	}
	readerProvider.takeRequests()
	unreadProvider.takeRequests()

	sessionDir := filepath.Join(workspace, "sessions")
	if err := os.MkdirAll(sessionDir, 0700); err != nil {
		t.Fatalf("create isolated normal CHAT session directory: %v", err)
	}
	chatRepo := sessionpersistence.NewJSONSessionRepository(sessionDir)
	chat := orchestrator.NewMessageOrchestrator(chatRepo, agents.Mio, agents.Shiro, nil, nil, nil, nil, nil)
	chat.SetTaskLifecycleManager(taskManager)
	chat.SetShiroChatAgent(agents.ShiroChat)
	readerPrompt := "親切そうな案内に従ううちに、立場が変わるような話を以前読んだ覚えはありますか。作品と、あなた自身に残った具体的な印象を読書記録に沿って話してください。記録にない内容は推測せず、分からないと言ってください。"
	ownerID := conversationRuntimeUserID(cfg)
	readerScope, err := domaintool.NewToolExecutionScope(
		"bookshelf-live-reader", domaintool.ActorKindUser, ownerID, ownerID,
		[]string{domaintool.DataScopePublic, domaintool.DataScopeUser}, domaintool.AuthenticationSourceHTTP,
	)
	if err != nil {
		t.Fatalf("construct isolated private reader scope: %v", err)
	}
	readerCtx := domaintool.WithToolExecutionScope(t.Context(), readerScope)
	readerChatID, readerSessionID, err := createBookshelfPrivateSession(readerCtx, chatRepo, "mio", ownerID)
	if err != nil {
		t.Fatalf("create private Mio CHAT session: %v", err)
	}
	readerResult, err := runBookshelfNormalChat(readerCtx, chat, "mio", readerPrompt, readerChatID, readerSessionID)
	if err != nil {
		t.Fatalf("normal CHAT for reader Mio: %v", err)
	}
	evidence.Reader = captureBookshelfLiveChat("mio", readerPrompt, readerResult, readerProvider.takeRequests(), evidence.Book.Reflections)
	evidence.ReaderStateAfter = bookshelfLiveStateForEdition(mustListBookshelfState(t, bookRuntime, "mio"), edition.ID)
	if err := requireAttributedBookRecall(evidence.Reader, bookshelfLiveBookTitle, evidence.Book.Reflections, "mio", true); err != nil {
		t.Fatal(err)
	}

	unreadPrompt := "親切そうな案内に従ううちに、立場が変わるような話を誰かが読んでいませんでしたか。その人がその話について感じたことも、読書記録に沿って教えてください。記録にない内容は推測せず、分からないと言ってください。"
	shiroScope, err := domaintool.NewToolExecutionScope(
		"bookshelf-live-unread", domaintool.ActorKindUser, ownerID, ownerID,
		[]string{domaintool.DataScopePublic, domaintool.DataScopeUser}, domaintool.AuthenticationSourceHTTP,
	)
	if err != nil {
		t.Fatalf("construct isolated private unread-agent scope: %v", err)
	}
	unreadCtx := domaintool.WithToolExecutionScope(t.Context(), shiroScope)
	unreadChatID, unreadSessionID, err := createBookshelfPrivateSession(unreadCtx, chatRepo, "shiro", ownerID)
	if err != nil {
		t.Fatalf("create private Shiro CHAT session: %v", err)
	}
	unreadResult, err := runBookshelfNormalChat(unreadCtx, chat, "shiro", unreadPrompt, unreadChatID, unreadSessionID)
	if err != nil {
		t.Fatalf("normal CHAT for previously unread Shiro: %v", err)
	}
	evidence.Unread = captureBookshelfLiveChat("shiro", unreadPrompt, unreadResult, unreadProvider.takeRequests(), evidence.Book.Reflections)
	evidence.UnreadStateAfter = bookshelfLiveStateForEdition(mustListBookshelfState(t, bookRuntime, "shiro"), edition.ID)
	if evidence.ReaderStateAfter.Status != "completed" || evidence.ReaderStateAfter.Cursor != len(edition.Units) || evidence.ReaderStateAfter.Reflections != len(edition.Units) {
		t.Fatalf("reader state after private recall = %+v, want fully completed edition", evidence.ReaderStateAfter)
	}
	if evidence.UnreadStateBefore.Status != "unread" || evidence.UnreadStateBefore.Cursor != 0 || evidence.UnreadStateBefore.Reflections != 0 ||
		evidence.UnreadStateAfter.Status != "unread" || evidence.UnreadStateAfter.Cursor != 0 || evidence.UnreadStateAfter.Reflections != 0 {
		t.Fatalf("Shiro reading state changed across recall: before=%+v after=%+v", evidence.UnreadStateBefore, evidence.UnreadStateAfter)
	}
	if err := requireAttributedBookRecall(evidence.Unread, bookshelfLiveBookTitle, evidence.Book.Reflections, "mio", false); err != nil {
		t.Fatal(err)
	}
	if len(evidence.Reader.RecallEvidence) == 0 || len(evidence.Unread.RecallEvidence) == 0 {
		t.Fatal("normal CHAT provider prompts did not contain the reader-attributed memory in both separate sessions")
	}
	if evidence.Reader.SessionID == evidence.Unread.SessionID {
		t.Fatalf("reader and unread-agent sessions are not distinct: %q", evidence.Reader.SessionID)
	}
	publicPrompt := "読書記録に、誰かが読んだ作品とその人の感想は残っていますか。公開情報から分かることだけ答えてください。"
	publicResult, err := runBookshelfNormalChat(t.Context(), chat, "mio", publicPrompt, "", "")
	if err != nil {
		t.Fatalf("normal public-scope CHAT: %v", err)
	}
	evidence.Public = captureBookshelfLiveChat("mio", publicPrompt, publicResult, readerProvider.takeRequests(), evidence.Book.Reflections)
	if len(evidence.Public.RecallEvidence) > 0 || len(evidence.Public.PromptMemoryMatches) > 0 {
		t.Fatal("public-scope CHAT provider request included private bookshelf title, reflection, or ReadingMemory data")
	}
	t.Logf("reader recall: %s", evidence.Reader.Response)
	t.Logf("unread Shiro recall: %s", evidence.Unread.Response)
}

func requireLoopbackLLMGateway(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" {
		return fmt.Errorf("live bookshelf E2E requires a valid configured LLM Gateway URL")
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "::1", "localhost":
		return nil
	default:
		return fmt.Errorf("live bookshelf E2E only accepts a loopback LLM Gateway; configured host=%q", u.Hostname())
	}
}

func bookshelfLiveWorkspace(t *testing.T) string {
	t.Helper()
	requested := strings.TrimSpace(os.Getenv(bookshelfLiveWorkspaceEnv))
	if requested == "" {
		return t.TempDir()
	}
	workspace, err := filepath.Abs(requested)
	if err != nil {
		t.Fatalf("resolve isolated bookshelf workspace: %v", err)
	}
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("locate repository for isolated bookshelf workspace")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(sourceFile), "../.."))
	testRoot := filepath.Join(repoRoot, "Tmp", "test-runtime")
	relative, err := filepath.Rel(testRoot, workspace)
	if err != nil || relative == "." || relative == ".." || strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		t.Fatalf("%s must be a dedicated child directory under %s", bookshelfLiveWorkspaceEnv, testRoot)
	}
	if err := os.MkdirAll(workspace, 0700); err != nil {
		t.Fatalf("create isolated bookshelf workspace: %v", err)
	}
	return workspace
}

func assertUnreadAgentHasNoBookshelfProgress(ctx context.Context, book *bookReadingRuntime, editionID, reader string) error {
	states, err := book.library.List(ctx, reader)
	if err != nil {
		return fmt.Errorf("read unread agent bookshelf state: %w", err)
	}
	for _, state := range states {
		if state.Edition.ID == editionID && (state.Cursor != 0 || state.Status != "unread" || len(state.Reflections) != 0) {
			return fmt.Errorf("unread agent %s has reading progress before recall: cursor=%d status=%q reflections=%d", reader, state.Cursor, state.Status, len(state.Reflections))
		}
	}
	return nil
}

func bookshelfLiveStateForEdition(states []bookshelfapp.ReadingState, editionID string) bookshelfLiveStateEvidence {
	result := bookshelfLiveStateEvidence{Status: "unread"}
	for _, state := range states {
		if state.Edition.ID != editionID {
			continue
		}
		result.Status = state.Status
		result.Cursor = state.Cursor
		result.Reflections = len(state.Reflections)
		return result
	}
	return result
}

func readBookshelfLiveReadingSnapshot(path string) (*bookshelfLiveReadingSnapshot, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var snapshot bookshelfLiveReadingSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return nil, fmt.Errorf("decode reading-state snapshot: %w", err)
	}
	return &snapshot, nil
}

func writeBookshelfLiveReadingSnapshot(path string, snapshot *bookshelfLiveReadingSnapshot) error {
	data, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

func mustListBookshelfState(t *testing.T, book *bookReadingRuntime, reader string) []bookshelfapp.ReadingState {
	t.Helper()
	states, err := book.library.List(t.Context(), reader)
	if err != nil {
		t.Fatalf("read %s bookshelf state after normal CHAT: %v", reader, err)
	}
	return states
}

func waitBookshelfPreparedRecall(ctx context.Context, runtime *conversationpersistence.PreparedRecallRuntime, ownerID string) error {
	deadline := time.NewTimer(30 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if capability, ok := runtime.CurrentCapability(); ok && capability.OwnerID() == ownerID && capability.UserScope() == "user:"+ownerID && capability.SourceVersion() != "" {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			diagnosticCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			diagnosticErr := runtime.Warm(diagnosticCtx)
			cancel()
			if diagnosticErr != nil {
				return fmt.Errorf("automatic prepared recall rebuild for owner %q did not become current within 30 seconds; diagnostic Warm failed: %w", ownerID, diagnosticErr)
			}
			return fmt.Errorf("automatic prepared recall rebuild for owner %q did not become current within 30 seconds; diagnostic Warm succeeded, so this run is not accepted", ownerID)
		case <-ticker.C:
		}
	}
}

func createBookshelfPrivateSession(ctx context.Context, repo *sessionpersistence.JSONSessionRepository, recipient, ownerID string) (string, string, error) {
	chatID := "bookshelf-live-" + recipient + "-" + string(modulecore.NewSessionID())
	address, err := domainconversation.NewChannelAddress("bookshelf-live-e2e", chatID)
	if err != nil {
		return "", "", fmt.Errorf("construct private CHAT address: %w", err)
	}
	now := time.Now().UTC()
	resolution, err := repo.LoadOrCreateCanonicalForOwnerSynchronously(ctx, now.Format("2006-01-02"), address, ownerID, now)
	if err != nil {
		return "", "", fmt.Errorf("create isolated owner-bound canonical session: %w", err)
	}
	if resolution.Session == nil || resolution.BoundOwnerID != ownerID {
		return "", "", fmt.Errorf("owner-bound session resolution returned an invalid owner or session")
	}
	if err := repo.WarmCanonicalIndex(ctx); err != nil {
		return "", "", fmt.Errorf("warm isolated owner-bound canonical session index: %w", err)
	}
	return chatID, resolution.Session.ID(), nil
}

func runBookshelfNormalChat(ctx context.Context, chat *orchestrator.MessageOrchestrator, recipient, prompt, chatID, sessionID string) (orchestrator.ProcessMessageResponse, error) {
	if chatID == "" {
		chatID = "bookshelf-live-" + recipient + "-" + string(modulecore.NewSessionID())
	}
	return chat.ProcessMessage(ctx, orchestrator.ProcessMessageRequest{
		SessionID:       sessionID,
		Channel:         "bookshelf-live-e2e",
		ChatID:          chatID,
		UserMessage:     prompt,
		To:              recipient,
		OperationSource: "human",
		AudioOutput:     orchestrator.AudioOutputDisabled,
	})
}

func captureBookshelfLiveChat(agentID, prompt string, result orchestrator.ProcessMessageResponse, requests []llm.GenerateRequest, reflections []string) bookshelfLiveChatEvidence {
	chatEvidence := bookshelfLiveChatEvidence{
		Agent:            agentID,
		SessionID:        result.SessionID,
		Route:            string(result.Route),
		Prompt:           prompt,
		Response:         result.Response,
		ProviderRequests: len(requests),
	}
	for _, request := range requests {
		for _, message := range request.Messages {
			for _, line := range strings.Split(message.Content, "\n") {
				if strings.Contains(line, bookshelfLiveBookTitle) || strings.Contains(line, "ReadingMemory") || containsReflectionReference(line, reflections) {
					chatEvidence.PromptMemoryMatches = append(chatEvidence.PromptMemoryMatches, clipBookshelfEvidence(line, 1400))
				}
			}
			for _, line := range strings.Split(message.Content, "\n") {
				memoryStart := strings.Index(line, "[ReadingMemory reader=mio]")
				if memoryStart >= 0 {
					memoryLine := strings.TrimSpace(line[memoryStart:])
					if strings.Contains(memoryLine, bookshelfLiveBookTitle) && containsReflectionReference(memoryLine, reflections) {
						chatEvidence.RecallEvidence = append(chatEvidence.RecallEvidence, memoryLine)
					}
				}
			}
		}
	}
	return chatEvidence
}

func requireAttributedBookRecall(got bookshelfLiveChatEvidence, title string, reflections []string, reader string, readerIsSpeaker bool) error {
	if got.Route != string(domainrouting.RouteCHAT) {
		return fmt.Errorf("%s normal entry selected route %q, want CHAT", got.Agent, got.Route)
	}
	if got.ProviderRequests == 0 {
		return fmt.Errorf("%s CHAT did not reach the configured real LLM provider", got.Agent)
	}
	if !strings.Contains(got.Response, title) {
		return fmt.Errorf("%s live response omitted remembered title: %q", got.Agent, got.Response)
	}
	responseLower := strings.ToLower(got.Response)
	if !readerIsSpeaker && !strings.Contains(responseLower, strings.ToLower(reader)) && !strings.Contains(got.Response, "ミオ") && !strings.Contains(got.Response, "みお") {
		return fmt.Errorf("%s live response omitted reader attribution %q: %q", got.Agent, reader, got.Response)
	}
	if len(got.RecallEvidence) == 0 {
		return fmt.Errorf("%s provider request did not contain the book memory; response alone is not recall evidence", got.Agent)
	}
	if !hasAttributedBookshelfEvidence(got.RecallEvidence, title, reflections, reader) {
		return fmt.Errorf("%s provider request did not contain the correct reader-attributed memory with a concrete stored reflection", got.Agent)
	}
	if !containsReflectionReference(got.Response, reflections) {
		return fmt.Errorf("%s live response did not mention a specific reflection stored in the completed reading record: %q", got.Agent, got.Response)
	}
	return nil
}

func hasAttributedBookshelfEvidence(lines []string, title string, reflections []string, reader string) bool {
	for _, line := range lines {
		if strings.Contains(line, "[ReadingMemory reader="+reader+"]") && strings.Contains(line, title) && containsReflectionReference(line, reflections) {
			return true
		}
	}
	return false
}

func containsReflectionReference(response string, reflections []string) bool {
	response = strings.ToLower(response)
	for _, reflection := range reflections {
		words := strings.Fields(reflection)
		if len(words) >= 3 && strings.Contains(response, strings.ToLower(strings.Join(words[:3], " "))) {
			return true
		}
		for start := 0; start+8 <= len([]rune(reflection)); start++ {
			phrase := string([]rune(reflection)[start : start+8])
			if strings.Contains(response, phrase) {
				return true
			}
		}
	}
	return false
}

func clipBookshelfEvidence(value string, maxRunes int) string {
	runes := []rune(value)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "…"
	}
	return value
}

func writeBookshelfLiveEvidence(evidence *bookshelfLiveEvidence) (string, error) {
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("locate repository for bookshelf live evidence")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(sourceFile), "../.."))
	runtimeRoot := filepath.Join(repoRoot, "Tmp", "test-runtime")
	if err := os.MkdirAll(runtimeRoot, 0700); err != nil {
		return "", err
	}
	runDir, err := os.MkdirTemp(runtimeRoot, "_bookshelf-live-")
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(evidence, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(runDir, "evidence.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		return "", err
	}
	return path, nil
}

type bookshelfLiveChild struct {
	command *exec.Cmd
	done    chan error
	logFile *os.File
}

func startBookshelfLiveBackends(t *testing.T, workspace string) (string, string) {
	t.Helper()
	redisPath := strings.TrimSpace(os.Getenv("RENCROW_BOOKSHELF_REDIS_BIN"))
	if redisPath == "" {
		var err error
		redisPath, err = exec.LookPath("redis-server")
		if err != nil {
			t.Fatalf("set RENCROW_BOOKSHELF_REDIS_BIN to the verified local Redis executable: %v", err)
		}
	}
	qdrantPath := strings.TrimSpace(os.Getenv("RENCROW_BOOKSHELF_QDRANT_BIN"))
	if qdrantPath == "" {
		var err error
		qdrantPath, err = exec.LookPath("qdrant")
		if err != nil {
			t.Fatalf("set RENCROW_BOOKSHELF_QDRANT_BIN to the verified local Qdrant executable: %v", err)
		}
	}

	redisPort := reserveBookshelfLivePort(t)
	qdrantHTTPPort := reserveBookshelfLivePort(t)
	qdrantGRPCPort := reserveBookshelfLivePort(t)
	redisDir := filepath.Join(workspace, "redis")
	if err := os.MkdirAll(redisDir, 0700); err != nil {
		t.Fatalf("create isolated Redis directory: %v", err)
	}
	redisConfig := filepath.Join(workspace, "redis.conf")
	redisLog := filepath.Join(workspace, "redis.log")
	contents := fmt.Sprintf("bind 127.0.0.1\nport %d\nprotected-mode yes\ndaemonize no\ndir %s\nsave \"\"\nappendonly no\nlogfile %s\n", redisPort, redisDir, redisLog)
	if err := os.WriteFile(redisConfig, []byte(contents), 0600); err != nil {
		t.Fatalf("write isolated Redis configuration: %v", err)
	}
	startBookshelfLiveChild(t, "redis", filepath.Join(workspace, "redis-process.log"), redisPath, redisConfig)
	waitBookshelfLiveService(t, "isolated Redis", func() error { return probeBookshelfLiveRedis(redisPort) })

	qdrantRoot := filepath.Join(workspace, "qdrant")
	qdrantConfig := map[string]any{
		"storage": map[string]any{
			"storage_path":   filepath.Join(qdrantRoot, "storage"),
			"snapshots_path": filepath.Join(qdrantRoot, "snapshots"),
		},
		"service": map[string]any{
			"host":      "127.0.0.1",
			"http_port": qdrantHTTPPort,
			"grpc_port": qdrantGRPCPort,
		},
		"telemetry_disabled": true,
	}
	encodedQdrantConfig, err := json.MarshalIndent(qdrantConfig, "", "  ")
	if err != nil {
		t.Fatalf("encode isolated Qdrant configuration: %v", err)
	}
	qdrantConfigPath := filepath.Join(workspace, "qdrant.yaml")
	if err := os.WriteFile(qdrantConfigPath, encodedQdrantConfig, 0600); err != nil {
		t.Fatalf("write isolated Qdrant configuration: %v", err)
	}
	startBookshelfLiveChild(t, "qdrant", filepath.Join(workspace, "qdrant-process.log"), qdrantPath, "--config-path", qdrantConfigPath, "--disable-telemetry")
	waitBookshelfLiveService(t, "isolated Qdrant", func() error { return probeBookshelfLiveQdrant(qdrantHTTPPort) })

	return "redis://127.0.0.1:" + strconv.Itoa(redisPort), net.JoinHostPort("127.0.0.1", strconv.Itoa(qdrantGRPCPort))
}

func startBookshelfLiveChild(t *testing.T, name, logPath, executable string, args ...string) {
	t.Helper()
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatalf("create %s process log: %v", name, err)
	}
	command := exec.Command(executable, args...)
	command.Dir = filepath.Dir(logPath)
	command.Stdout, command.Stderr = logFile, logFile
	if err := command.Start(); err != nil {
		_ = logFile.Close()
		t.Fatalf("start isolated %s process: %v", name, err)
	}
	child := &bookshelfLiveChild{command: command, done: make(chan error, 1), logFile: logFile}
	go func() { child.done <- command.Wait() }()
	t.Cleanup(func() {
		if command.Process != nil {
			_ = command.Process.Signal(os.Interrupt)
			select {
			case <-child.done:
			case <-time.After(5 * time.Second):
				_ = command.Process.Kill()
				<-child.done
			}
		}
		_ = logFile.Close()
	})
}

func reserveBookshelfLivePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve isolated loopback port: %v", err)
	}
	defer listener.Close()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatal("reserved loopback listener has an unexpected address type")
	}
	return address.Port
}

func waitBookshelfLiveService(t *testing.T, name string, probe func() error) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		if err := probe(); err == nil {
			return
		} else {
			lastErr = err
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("%s did not become ready within 30 seconds: %v", name, lastErr)
}

func probeBookshelfLiveRedis(port int) error {
	conn, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 250*time.Millisecond)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(250 * time.Millisecond))
	if _, err := conn.Write([]byte("*1\r\n$4\r\nPING\r\n")); err != nil {
		return err
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		return err
	}
	if strings.TrimSpace(line) != "+PONG" {
		return fmt.Errorf("unexpected Redis PING response %q", strings.TrimSpace(line))
	}
	return nil
}

func probeBookshelfLiveQdrant(port int) error {
	client := http.Client{Timeout: 500 * time.Millisecond}
	response, err := client.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/")
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("Qdrant root returned HTTP %d", response.StatusCode)
	}
	return nil
}
