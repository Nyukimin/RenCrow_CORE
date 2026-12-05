package conversation

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	domconv "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domaintool "github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

type ownerRecallVectorSpy struct {
	mockVectorDBStore
	ownerID string
	session string
	results []*domconv.ThreadSummary
	err     error
}

func (s *ownerRecallVectorSpy) SearchSimilarForOwner(_ context.Context, _ []float32, ownerID, sessionID string, _ int) ([]*domconv.ThreadSummary, error) {
	s.ownerID, s.session = ownerID, sessionID
	return s.results, s.err
}

func TestStoreReadingMemoryWritesOwnerScopedDocumentAndReplaysOnce(t *testing.T) {
	l1 := &mockL1Store{}
	archive := &mockArchiveSQLiteStore{}
	vector := &mockVectorDBStore{}
	manager := &RealConversationManager{
		l1Store: l1, archiveStore: archive, vectordbStore: vector,
		embedder:   &mockEmbeddingProvider{vec: []float32{0.1, 0.2}},
		summarizer: &mockSummarizer{summary: "Aka wonders who left the gate open.", keywords: []string{"gate", "garden", "question"}},
	}
	mutationOwners := []string{}
	manager.WithLongTermMemoryMutationCallback(func(ownerID string) {
		mutationOwners = append(mutationOwners, ownerID)
	})
	record := domconv.ReadingMemoryRecord{
		ReaderAgent: domconv.SpeakerAka, WorkID: "garden", Title: "The Garden", EditionID: "print-1", UnitID: "chapter-2",
		SourceRef: "page:12", SourceKind: "print", TextObservation: "The gate is open.",
		FigureObservation: "A hinge is broken.\nThe latch points inward.", Reflection: "I wonder who\n opened it. ", RecordedAt: time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC),
	}
	if err := manager.StoreReadingMemory(context.Background(), "owner-a", record); err != nil {
		t.Fatalf("StoreReadingMemory: %v", err)
	}
	if err := manager.StoreReadingMemory(context.Background(), "owner-a", record); err != nil {
		t.Fatalf("idempotent StoreReadingMemory replay: %v", err)
	}
	if len(l1.saved) != 1 || len(archive.saved) != 1 || len(vector.saved) != 2 {
		t.Fatalf("saved L1=%d archive=%d vector=%d; want 1, 1, and replay upserts", len(l1.saved), len(archive.saved), len(vector.saved))
	}
	event := l1.saved[0]
	summary := archive.saved[0]
	if event.ThreadKind != modulecore.ThreadKindDocument || event.Speaker != domconv.SpeakerAka || event.Meta["reader_agent"] != "aka" {
		t.Fatalf("L1 attribution=%+v, want document by aka", event)
	}
	if summary.ThreadKind != modulecore.ThreadKindDocument || summary.OwnerID != "owner-a" || summary.Domain != domconv.ReadingMemoryDomain || len(summary.Embedding) == 0 {
		t.Fatalf("L2 summary scope=%+v, want owner-scoped searchable document", summary)
	}
	if !contains(summary.Summary, "reader=aka") || !contains(summary.Summary, "reader reflection=I wonder who opened it.") || strings.ContainsAny(summary.Summary, "\r\n") {
		t.Fatalf("L2 summary lost reader attribution/reflection: %q", summary.Summary)
	}
	if len(mutationOwners) != 2 || mutationOwners[0] != "owner-a" || mutationOwners[1] != "owner-a" {
		t.Fatalf("long-term mutation callbacks=%v, want owner invalidation for first save and successful retry", mutationOwners)
	}
	if err := domconv.ValidateSummaryResidual(domconv.SummaryResidual{Summary: summary.Summary, Keywords: summary.Keywords}); err != nil {
		t.Fatalf("reading memory summary is not canonical: %v", err)
	}
}

func TestOwnerRecallUsesSingleOwnerFilteredL2SearchAndKeepsCurrentSessionLegacy(t *testing.T) {
	sessionID := conversationTestSessionID("reading-recall-owner-a")
	active := &domconv.Thread{ID: modulecore.NewThreadID(), ThreadSeq: 1, ThreadKind: modulecore.ThreadKindUserConversation, SessionID: sessionID, Status: domconv.ThreadActive, Turns: []domconv.Message{{Speaker: domconv.SpeakerUser, Msg: "What happened in the garden?"}}}
	vector := &ownerRecallVectorSpy{results: []*domconv.ThreadSummary{
		{ThreadID: modulecore.NewThreadID(), ThreadSeq: 1, ThreadKind: modulecore.ThreadKindDocument, Domain: domconv.ReadingMemoryDomain, SessionID: "other-session", OwnerID: "owner-a", Summary: "reader=aka; The gate was open.", Roles: []string{"aka"}},
		{ThreadID: modulecore.NewThreadID(), ThreadSeq: 1, ThreadKind: modulecore.ThreadKindDocument, SessionID: "other-session", OwnerID: "owner-b", Summary: "reader=mio; The house was empty.", Roles: []string{"mio"}},
		{ThreadID: modulecore.NewThreadID(), ThreadSeq: 1, ThreadKind: modulecore.ThreadKindUserConversation, SessionID: sessionID, Summary: "legacy current-session memory"},
		{ThreadID: modulecore.NewThreadID(), ThreadSeq: 1, ThreadKind: modulecore.ThreadKindUserConversation, SessionID: "legacy-other-session", Summary: "legacy other-session memory"},
	}}
	manager := &RealConversationManager{embedder: &mockEmbeddingProvider{vec: []float32{0.1}}, vectordbStore: vector}
	ctx := context.WithValue(context.Background(), conversationTurnOwnerReadScopeKey{}, conversationTurnOwnerReadScope{sessionID: sessionID, ownerID: "owner-a", head: active})
	got, err := manager.Recall(ctx, sessionID, "garden", 5)
	if err != nil {
		t.Fatalf("Recall: %v", err)
	}
	if vector.ownerID != "owner-a" || vector.session != sessionID {
		t.Fatalf("owner search scope=(%q,%q), want (owner-a,%q)", vector.ownerID, vector.session, sessionID)
	}
	joined := ""
	for _, message := range got {
		joined += message.Msg + "\n"
	}
	if !contains(joined, "reader=aka") || !contains(joined, "legacy current-session memory") {
		t.Fatalf("owner recall lost reading or current-session history: %s", joined)
	}
	if contains(joined, "house was empty") || contains(joined, "legacy other-session memory") {
		t.Fatalf("owner recall leaked another scope: %s", joined)
	}
	if !contains(joined, "ReadingMemory reader=aka") {
		t.Fatalf("document recall does not identify its reader: %s", joined)
	}
}

func TestOwnerRecallVectorFailureDoesNotFailNormalChat(t *testing.T) {
	sessionID := conversationTestSessionID("reading-recall-failure")
	active := &domconv.Thread{ID: modulecore.NewThreadID(), ThreadSeq: 1, ThreadKind: modulecore.ThreadKindUserConversation, SessionID: sessionID, Status: domconv.ThreadActive, Turns: []domconv.Message{{Speaker: domconv.SpeakerUser, Msg: "hello"}}}
	vector := &ownerRecallVectorSpy{err: errors.New("vector unavailable")}
	manager := &RealConversationManager{embedder: &mockEmbeddingProvider{vec: []float32{0.1}}, vectordbStore: vector}
	ctx := context.WithValue(context.Background(), conversationTurnOwnerReadScopeKey{}, conversationTurnOwnerReadScope{sessionID: sessionID, ownerID: "owner-a", head: active})
	got, err := manager.Recall(ctx, sessionID, "hello", 3)
	if err != nil || len(got) != 1 || got[0].Msg != "hello" {
		t.Fatalf("Recall after owner L2 failure=(%v,%v), want ordinary active conversation retained", got, err)
	}
}

func TestRecallForOwnerUsesAuthenticatedBindingForFirstPrivateTurnWithoutCreatingSession(t *testing.T) {
	const ownerID = "ren"
	sessionID := conversationTestSessionID("new-private-session")
	l1, err := l1sqlite.NewL1SQLiteStore(filepath.Join(t.TempDir(), "first-private-session.db"))
	if err != nil {
		t.Fatalf("NewL1SQLiteStore: %v", err)
	}
	defer l1.Close()
	redis := newMockRedisStore()
	vector := &ownerRecallVectorSpy{results: []*domconv.ThreadSummary{{
		ThreadID: modulecore.NewThreadID(), ThreadSeq: 1, ThreadKind: modulecore.ThreadKindDocument,
		SessionID: "reading-session", OwnerID: ownerID, Domain: domconv.ReadingMemoryDomain,
		Summary: "reader=mio; title=注文の多い料理店; reflection=the doors were frightening", Roles: []string{"mio"},
	}}}
	manager := &RealConversationManager{redisStore: redis, l1Store: l1, vectordbStore: vector, embedder: &mockEmbeddingProvider{vec: []float32{0.1}}}
	ctx := privateSessionBindingContext(t, sessionID, ownerID, false)
	address, err := domconv.NewChannelAddress("viewer", "cmd:"+ownerID)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := domconv.NewSessionBindingWithPublicationIncarnation(modulecore.SessionID(sessionID), address, domconv.SessionAudiencePrivate, ownerID, 1, "publication-1")
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := domaintool.ToolExecutionScopeFromContext(ctx)
	ctx = domconv.WithSessionBinding(domaintool.WithToolExecutionScope(context.Background(), scope), binding)
	got, err := manager.recallForOwner(ctx, sessionID, ownerID, "この本の感想は？", 3)
	if err != nil {
		t.Fatalf("first-turn recallForOwner: %v", err)
	}
	if vector.ownerID != ownerID || len(got) != 1 || !strings.Contains(got[0].Msg, "注文の多い料理店") {
		t.Fatalf("first-turn owner recall scope/result=(%q,%v)", vector.ownerID, got)
	}
	if len(redis.sessions) != 0 {
		t.Fatalf("read-only first-turn recall created Redis session state: %#v", redis.sessions)
	}
	if _, err := manager.recallForOwner(privateSessionBindingContext(t, sessionID, ownerID, false), sessionID, ownerID, "この本の感想は？", 3); err == nil {
		t.Fatal("cold first-turn recall admitted a binding without a publication incarnation")
	}
	if _, err := manager.recallForOwner(ctx, sessionID, "another-owner", "この本の感想は？", 3); err == nil {
		t.Fatal("first-turn recall admitted an owner that disagreed with the authenticated session binding")
	}
}

func TestReadingMemoryEmbeddingFailureLeavesRetryableL1AndReturnsError(t *testing.T) {
	l1 := &mockL1Store{}
	manager := &RealConversationManager{l1Store: l1, archiveStore: &mockArchiveSQLiteStore{}, vectordbStore: &mockVectorDBStore{}, embedder: &mockEmbeddingProvider{err: errors.New("embed failed")}}
	record := domconv.ReadingMemoryRecord{ReaderAgent: domconv.SpeakerAka, WorkID: "work", Title: "title", EditionID: "edition", UnitID: "unit", Reflection: "thought", RecordedAt: time.Unix(10, 0)}
	if err := manager.StoreReadingMemory(context.Background(), "owner", record); err == nil {
		t.Fatal("StoreReadingMemory accepted an unsearchable record after embedding failed")
	}
	if len(l1.saved) != 1 {
		t.Fatalf("L1 record count=%d, want one retryable source record", len(l1.saved))
	}
	if err := manager.StoreReadingMemory(context.Background(), "owner", record); err == nil {
		t.Fatal("StoreReadingMemory retry unexpectedly succeeded with a failing embedder")
	}
	if len(l1.saved) != 1 {
		t.Fatalf("retry duplicated L1 record: %d", len(l1.saved))
	}
}

func TestReadingMemoryWithoutEmbedderKeepsL1SourceForRetry(t *testing.T) {
	l1 := &mockL1Store{}
	manager := &RealConversationManager{l1Store: l1, archiveStore: &mockArchiveSQLiteStore{}, vectordbStore: &mockVectorDBStore{}}
	record := domconv.ReadingMemoryRecord{ReaderAgent: domconv.SpeakerAka, WorkID: "work", Title: "title", EditionID: "edition", UnitID: "unit", Reflection: "thought", RecordedAt: time.Unix(10, 0)}
	if err := manager.StoreReadingMemory(context.Background(), "owner", record); err == nil {
		t.Fatal("StoreReadingMemory accepted an unsearchable record without an embedder")
	}
	if len(l1.saved) != 1 {
		t.Fatalf("L1 record count=%d, want source retained before long-term setup failure", len(l1.saved))
	}
}

func contains(value, part string) bool {
	return strings.Contains(value, part)
}
