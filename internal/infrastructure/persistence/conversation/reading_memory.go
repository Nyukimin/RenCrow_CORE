package conversation

import (
	"context"
	"errors"
	"fmt"
	"strings"

	domconv "github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/conversation/l1sqlite"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

// StoreReadingMemory records one attributed reading unit in L1, summarizes it
// through the shared conversation summarizer, and publishes it to owner-scoped
// L2. The stable reader/edition/unit identity makes retries idempotent.
func (r *RealConversationManager) StoreReadingMemory(ctx context.Context, ownerID string, record domconv.ReadingMemoryRecord) error {
	if r == nil || ctx == nil || r.l1Store == nil || r.archiveStore == nil {
		return errors.New("reading memory persistence is unavailable")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	sessionID, threadID, memoryID, err := domconv.ReadingMemoryIdentity(ownerID, record)
	if err != nil {
		return err
	}
	domain := domconv.ReadingMemoryDomain
	message, err := domconv.ReadingMemoryMessage(record, memoryID)
	if err != nil {
		return err
	}

	// A record's session and thread are private to one owner and one edition
	// unit. Serializing this check/write pair also prevents duplicate retries
	// through the same manager instance.
	r.threadMu.Lock()
	events, err := r.l1Store.RecentBySession(ctx, string(sessionID), 8)
	if err != nil {
		r.threadMu.Unlock()
		return fmt.Errorf("read existing reading memory L1 record: %w", err)
	}
	if len(events) > 0 {
		if len(events) != 1 || events[0].ThreadID != threadID || events[0].ThreadKind != modulecore.ThreadKindDocument ||
			events[0].Speaker != record.ReaderAgent || events[0].Message != message.Msg || events[0].Meta["reading_memory_id"] != memoryID ||
			!events[0].CreatedAt.IsZero() && !events[0].CreatedAt.Equal(record.RecordedAt.UTC()) {
			r.threadMu.Unlock()
			return errors.New("reading memory identity conflicts with an existing L1 record")
		}
	} else {
		if err := r.l1Store.SaveMessage(ctx, string(sessionID), threadID, 1, modulecore.ThreadKindDocument,
			"conv:"+string(threadID), message, l1sqlite.MemoryStateObserved); err != nil {
			r.threadMu.Unlock()
			return fmt.Errorf("save reading memory to L1: %w", err)
		}
	}
	r.threadMu.Unlock()

	if r.vectordbStore == nil {
		return errors.New("reading memory long-term search is unavailable")
	}

	if existing, getErr := r.archiveStore.GetThreadSummary(ctx, threadID); getErr == nil {
		if existing == nil || existing.ThreadKind != modulecore.ThreadKindDocument || existing.Domain != domain || existing.SessionID != string(sessionID) || existing.OwnerID != ownerID {
			return errors.New("reading memory L2 identity conflicts with the existing summary")
		}
		if err := r.republishReadingMemorySummary(ctx, existing); err != nil {
			return err
		}
		r.notifyLongTermMemoryMutation(ownerID)
		return nil
	} else if !errors.Is(getErr, domconv.ErrThreadNotFound) {
		return fmt.Errorf("read existing reading memory L2 summary: %w", getErr)
	}
	if r.embedder == nil {
		return errors.New("reading memory embedding is unavailable")
	}

	occurredAt := record.RecordedAt.UTC()
	closedAt := occurredAt
	thread := &domconv.Thread{
		ID: threadID, ThreadSeq: 1, ThreadKind: modulecore.ThreadKindDocument,
		SessionID: string(sessionID), Domain: domain, Turns: []domconv.Message{message},
		Targets: []string{}, Cooldown: map[string]int{}, StartTime: occurredAt,
		EndTime: &closedAt, Status: domconv.ThreadClosed,
	}
	residual, generationMode, failureCode := r.generateSummaryResidual(ctx, thread)
	residual = attributedReadingMemoryResidual(record, residual)
	var embedding []float32
	vector, embedErr := r.embedder.Embed(ctx, residual.Summary)
	if embedErr != nil {
		return fmt.Errorf("embed reading memory for shared L2 search: %w", embedErr)
	}
	embedding = vector
	if len(embedding) == 0 {
		return errors.New("embed reading memory for shared L2 search: embedding is empty")
	}
	summary, receipt, err := buildThreadSummary(thread, residual, generationMode, failureCode, embedding)
	if err != nil {
		return fmt.Errorf("build reading memory L2 summary: %w", err)
	}
	summary.OwnerID = strings.TrimSpace(ownerID)
	if err := r.archiveStore.SaveThreadSummaryWithReceipt(ctx, summary, receipt); err != nil {
		return fmt.Errorf("save reading memory to shared L2 archive: %w", err)
	}
	r.notifyLongTermMemoryMutation(ownerID)
	if len(summary.Embedding) > 0 {
		if err := r.vectordbStore.SaveThreadSummary(ctx, summary); err != nil {
			return fmt.Errorf("publish reading memory to shared L2 vector index: %w", err)
		}
	}
	return nil
}

func attributedReadingMemoryResidual(record domconv.ReadingMemoryRecord, residual domconv.SummaryResidual) domconv.SummaryResidual {
	parts := []string{
		fmt.Sprintf("reader=%s", record.ReaderAgent),
		fmt.Sprintf("work=%s", truncateReadingMemorySummary(record.WorkID, 80)),
		fmt.Sprintf("title=%s", truncateReadingMemorySummary(record.Title, 100)),
		fmt.Sprintf("edition=%s", truncateReadingMemorySummary(record.EditionID, 80)),
		fmt.Sprintf("unit=%s", truncateReadingMemorySummary(record.UnitID, 80)),
	}
	if record.SourceRef != "" {
		parts = append(parts, "source="+truncateReadingMemorySummary(record.SourceRef, 100))
	}
	if record.SourceKind != "" {
		parts = append(parts, "source kind="+truncateReadingMemorySummary(record.SourceKind, 60))
	}
	if record.Reflection != "" {
		parts = append(parts, "reader reflection="+truncateReadingMemorySummary(record.Reflection, 240))
	}
	if record.TextObservation != "" {
		parts = append(parts, "text observation="+truncateReadingMemorySummary(record.TextObservation, 120))
	}
	if record.FigureObservation != "" {
		parts = append(parts, "figure observation="+truncateReadingMemorySummary(record.FigureObservation, 120))
	}
	if residual.Summary != "" {
		parts = append(parts, "summary="+truncateReadingMemorySummary(residual.Summary, 240))
	}
	residual.Summary = truncateReadingMemorySummary(strings.Join(parts, "; "), 1024)
	return residual
}

func truncateReadingMemorySummary(value string, maxRunes int) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) <= maxRunes {
		return strings.TrimSpace(value)
	}
	return strings.TrimSpace(string(runes[:maxRunes]))
}

func (r *RealConversationManager) republishReadingMemorySummary(ctx context.Context, summary *domconv.ThreadSummary) error {
	if summary == nil || summary.ThreadKind != modulecore.ThreadKindDocument {
		return errors.New("stored reading memory summary is invalid")
	}
	if len(summary.Embedding) == 0 && r.embedder != nil {
		embedding, err := r.embedder.Embed(ctx, summary.Summary)
		if err != nil {
			return fmt.Errorf("rebuild reading memory embedding: %w", err)
		}
		summary.Embedding = embedding
	}
	if len(summary.Embedding) == 0 {
		return errors.New("reading memory has no persisted search embedding")
	}
	if r.vectordbStore == nil {
		return errors.New("reading memory vector index is unavailable")
	}
	if err := r.vectordbStore.SaveThreadSummary(ctx, summary); err != nil {
		return fmt.Errorf("republish reading memory to shared L2 vector index: %w", err)
	}
	return nil
}

func readingMemoryOwnerFromScope(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	scope, ok := ctx.Value(conversationTurnOwnerReadScopeKey{}).(conversationTurnOwnerReadScope)
	if !ok || strings.TrimSpace(scope.ownerID) == "" {
		return "", false
	}
	return scope.ownerID, true
}
