package gmailintake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	appbacklog "github.com/Nyukimin/RenCrow_CORE/internal/application/backlog"
	domainbacklog "github.com/Nyukimin/RenCrow_CORE/internal/domain/backlog"
	domainexecution "github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
	domainkm "github.com/Nyukimin/RenCrow_CORE/internal/domain/knowledgememory"
	domaintool "github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
	modulewebgather "github.com/Nyukimin/RenCrow_CORE/modules/webgather"
)

const (
	gmailSchema         = "rencrow.gmail.v1"
	gmailPolicyRevision = "gmail-daily-routing-v4"
	gmailDailySubject   = "AI・政治デイリーブリーフ"
	gmailIntakePurpose  = "メールに記載された仕様をRenCrowへ取り込むために検討する"
	maxGmailMessages    = 100
	maxGmailTextBytes   = 128 << 10
	// Mirrors boardcommunication.maxDiaryTextBytes: BOARD limits Body+Reflection together.
	maxGmailDiaryCombinedTextBytes = 128 << 10
	maxGmailSnapshotBytes          = 32 << 10
	maxGmailProposals              = gmailBriefMaxTopics
	maxGmailKnowledgeItems         = gmailBriefMaxTopics
	maxGmailTopicOutcomes          = gmailBriefMaxTopics
	maxGmailReasonBytes            = 512
	maxGmailSourceSummary          = 8 << 10
)

// GmailEnvelopeSchema is the persisted/transport schema owned by CORE.
// Infrastructure stores use this value when validating the cursor envelope.
const GmailEnvelopeSchema = gmailSchema

var ErrGmailIntakeBusy = errors.New("Gmail intake is already running")

var errGmailDiaryPayloadTooLarge = errors.New("composed diary exceeds BOARD payload limit")
var errGmailDiaryRemoteConflict = errors.New("BOARD diary does not match acknowledged Gmail sources")

// ErrGmailKnowledgeWriterUnavailable means a daily brief produced a
// Knowledge outcome but the owner persistence boundary was not wired. The
// intake fails closed instead of silently dropping that topic.
var ErrGmailKnowledgeWriterUnavailable = errors.New("Gmail knowledge writer unavailable")

type GmailKnowledgeWriterUnavailableError struct{ Reason string }

func (e *GmailKnowledgeWriterUnavailableError) Error() string {
	if e == nil || strings.TrimSpace(e.Reason) == "" {
		return ErrGmailKnowledgeWriterUnavailable.Error()
	}
	return ErrGmailKnowledgeWriterUnavailable.Error() + ": " + strings.TrimSpace(e.Reason)
}

func (e *GmailKnowledgeWriterUnavailableError) Unwrap() error {
	return ErrGmailKnowledgeWriterUnavailable
}

// GmailIntake is the CORE owner boundary for the bounded Gmail -> Atlas and
// private Knowledge flow.
// The collector and evaluator are injected so this type never owns provider
// credentials, model routing, or web collection.
type GmailIntake struct {
	account         string
	userID          string
	collector       GmailCollector
	evaluator       GmailBriefEvaluator
	receipts        GmailReceiptStore
	atlas           *appbacklog.Service
	knowledgeWriter GmailKnowledgeWriter
	archiveWriter   GmailPersonalArchiveWriter
	diaryWriter     GmailDiaryWriter
	startBackfill   func() bool
	clock           func() time.Time
	mu              sync.Mutex
}

func NewGmailIntake(account, userID string, collector GmailCollector, evaluator GmailBriefEvaluator, receipts GmailReceiptStore, atlas *appbacklog.Service) *GmailIntake {
	return &GmailIntake{
		account:   strings.TrimSpace(account),
		userID:    strings.TrimSpace(userID),
		collector: collector,
		evaluator: evaluator,
		receipts:  receipts,
		atlas:     atlas,
		clock:     func() time.Time { return time.Now().UTC() },
	}
}

// WithClock keeps receipt timestamps owned by Gmail intake while allowing
// deterministic owner tests. The Atlas service clock is deliberately not used.
func (g *GmailIntake) WithClock(clock func() time.Time) *GmailIntake {
	if g != nil && clock != nil {
		g.clock = clock
	}
	return g
}

// WithKnowledgeWriter wires the existing CORE Knowledge owner store. It is a
// construction-time setter; the writer remains behind the intake owner route.
func (g *GmailIntake) WithKnowledgeWriter(writer GmailKnowledgeWriter) *GmailIntake {
	if g != nil {
		g.knowledgeWriter = writer
	}
	return g
}

func (g *GmailIntake) WithPersonalArchiveWriter(writer GmailPersonalArchiveWriter) *GmailIntake {
	if g != nil {
		g.archiveWriter = writer
	}
	return g
}

func (g *GmailIntake) WithDiaryWriter(writer GmailDiaryWriter) *GmailIntake {
	if g != nil {
		g.diaryWriter = writer
	}
	return g
}

func (g *GmailIntake) WithDiaryBackfillStarter(start func() bool) *GmailIntake {
	if g != nil {
		g.startBackfill = start
	}
	return g
}

func (g *GmailIntake) StartGmailDiaryBackfill() bool {
	return g != nil && g.startBackfill != nil && g.startBackfill()
}

// Receipts is the authenticated owner read surface. The configured account is
// always used; a caller cannot select another account through this API.
func (g *GmailIntake) Receipts(ctx context.Context, limit int) ([]GmailReceipt, error) {
	if err := g.validateReceiptReadContext(ctx); err != nil {
		return nil, err
	}
	if g == nil || g.receipts == nil {
		return nil, errors.New("Gmail receipt store is unavailable")
	}
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	return g.receipts.List(ctx, g.account, limit)
}

// SupportsCheckpointYield declares the existing message/receipt ownership
// boundary, never permission to cancel a provider or a partial publication.
func (g *GmailIntake) SupportsCheckpointYield() bool { return g != nil }

// gmailYieldBeforeUnit is used only before starting the next independently
// replay-safe message or provider page. The scope retains all durable source
// receipts, and must not advance a cursor past an unprocessed message.
func gmailYieldBeforeUnit(ctx context.Context, report *GmailRunReport) error {
	if err := domainexecution.CheckpointYield(ctx); err != nil {
		report.HasMore = true
		return err
	}
	return nil
}

func (g *GmailIntake) Run(ctx context.Context) (GmailRunReport, error) {
	var report GmailRunReport
	if err := g.validateRunContext(ctx); err != nil {
		return report, err
	}
	if !g.mu.TryLock() {
		return report, ErrGmailIntakeBusy
	}
	defer g.mu.Unlock()
	if err := g.validateDependencies(); err != nil {
		return report, err
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	report.Account = g.account

	cursor, err := g.receipts.Cursor(ctx, g.account, GmailQuery)
	if err != nil {
		return report, fmt.Errorf("read Gmail cursor: %w", err)
	}
	storedReceipts, err := g.receipts.List(ctx, g.account, maxGmailMessages)
	if err != nil {
		return report, fmt.Errorf("list Gmail receipts: %w", err)
	}
	eligibleReceipts := make([]GmailReceipt, 0, 1)
	for _, receipt := range storedReceipts {
		if isGmailReceiptEligibleForReprocess(receipt) {
			eligibleReceipts = append(eligibleReceipts, receipt)
		}
	}

	processForReport := func(message GmailMessage) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := gmailYieldBeforeUnit(ctx, &report); err != nil {
			return err
		}
		report.Processed++
		created, status, ids, err := g.processMessage(ctx, message)
		if err != nil {
			return err
		}
		report.Created += created
		report.BacklogItemIDs = appendUniqueStrings(report.BacklogItemIDs, ids)
		processedReceipt, found, receiptErr := g.receipts.Get(ctx, g.account, message.ID)
		if receiptErr != nil {
			return fmt.Errorf("read processed Gmail receipt: %w", receiptErr)
		}
		if found {
			report.KnowledgeItemIDs = appendUniqueStrings(report.KnowledgeItemIDs, processedReceipt.KnowledgeItemIDs)
		}
		switch status {
		case "skipped":
			report.Skipped++
		case "blocked":
			report.Blocked++
		}
		return nil
	}
	if len(eligibleReceipts) > 0 {
		// Reprocess one old outputless terminal receipt before collection. The
		// cursor remains untouched so a pending page is retried after the
		// bounded replay budget is exhausted.
		report.HasMore = strings.TrimSpace(cursor) != "" || len(eligibleReceipts) > 1
		if err := processForReport(eligibleReceipts[0].Message); err != nil {
			return report, err
		}
		return report, nil
	}
	if err := gmailYieldBeforeUnit(ctx, &report); err != nil {
		return report, err
	}
	page, err := g.collector.Collect(ctx, cursor)
	if err != nil {
		// A stale cursor can make a provider repeatedly fail. Reset it only for
		// a non-cancelled provider failure, and retain the original failure as
		// the operation result.
		if cursor != "" && ctx.Err() == nil {
			if resetErr := g.receipts.SaveCursor(ctx, g.account, GmailQuery, ""); resetErr != nil {
				return report, errors.Join(fmt.Errorf("Gmail collection failed"), fmt.Errorf("reset Gmail cursor: %w", resetErr))
			}
		}
		return report, fmt.Errorf("Gmail collection failed: %w", err)
	}
	if err := validateGmailPage(page, g.account); err != nil {
		return report, err
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}

	for _, message := range page.Messages {
		if err := processForReport(message); err != nil {
			return report, err
		}
	}

	if err := ctx.Err(); err != nil {
		return report, err
	}
	if err := g.receipts.SaveCursor(ctx, g.account, GmailQuery, page.NextPageToken); err != nil {
		return report, fmt.Errorf("save Gmail cursor: %w", err)
	}
	report.HasMore = strings.TrimSpace(page.NextPageToken) != ""
	return report, nil
}

// RunDiaryBackfill explicitly scans every page of the fixed Lumina diary
// query. It shares the normal execution lock and source receipts but never
// reads or advances the general Gmail cursor.
func (g *GmailIntake) RunDiaryBackfill(ctx context.Context) (GmailRunReport, error) {
	var report GmailRunReport
	if err := g.validateRunContext(ctx); err != nil {
		return report, err
	}
	if !g.mu.TryLock() {
		return report, ErrGmailIntakeBusy
	}
	defer g.mu.Unlock()
	if g == nil || g.receipts == nil || strings.TrimSpace(g.account) == "" || strings.TrimSpace(g.userID) == "" {
		return report, errors.New("Gmail diary backfill dependencies are unavailable")
	}
	collector, ok := g.collector.(GmailDiaryCollector)
	if !ok {
		return report, errors.New("Gmail diary backfill collector is unavailable")
	}
	if err := gmailYieldBeforeUnit(ctx, &report); err != nil {
		return report, err
	}
	if err := g.resolvePendingDiaryPublicationIntents(ctx); err != nil {
		return report, fmt.Errorf("resolve pending BOARD diary publication: %w", err)
	}
	report.Account = g.account
	pageToken := ""
	for {
		if err := ctx.Err(); err != nil {
			return report, err
		}
		if err := gmailYieldBeforeUnit(ctx, &report); err != nil {
			return report, err
		}
		page, err := collector.CollectDiaries(ctx, pageToken)
		if err != nil {
			return report, fmt.Errorf("Gmail diary backfill collection failed: %w", err)
		}
		if err := validateGmailPageForQuery(page, g.account, GmailDiaryQuery); err != nil {
			return report, err
		}
		for _, message := range page.Messages {
			if err := ctx.Err(); err != nil {
				return report, err
			}
			if err := gmailYieldBeforeUnit(ctx, &report); err != nil {
				return report, err
			}
			report.Processed++
			created, status, ids, err := g.processMessage(ctx, message)
			if err != nil {
				return report, err
			}
			report.Created += created
			report.BacklogItemIDs = appendUniqueStrings(report.BacklogItemIDs, ids)
			_, _, err = g.receipts.Get(ctx, g.account, message.ID)
			if err != nil {
				return report, fmt.Errorf("read backfilled diary receipt: %w", err)
			}
			switch status {
			case "skipped":
				report.Skipped++
			case "blocked":
				report.Blocked++
			}
		}
		pageToken = page.NextPageToken
		if strings.TrimSpace(pageToken) == "" {
			break
		}
	}
	return report, nil
}

func isGmailReceiptEligibleForReprocess(receipt GmailReceipt) bool {
	switch receipt.PolicyRevision {
	case "", "gmail-daily-routing-v1", "gmail-daily-routing-v2", "gmail-daily-routing-v3":
		// Preserve the existing legacy replay allowlist and include v3 for
		// the current bounded migration. Unknown and future revisions remain
		// terminal until their own migration defines their semantics.
	default:
		return false
	}
	if receipt.Status != "blocked" && receipt.Status != "skipped" {
		return false
	}
	class := classifyGmailSubject(receipt.Message.Subject)
	if class != gmailSubjectDaily && class != gmailSubjectDirect {
		return false
	}
	return len(receipt.Prepared) == 0 && len(receipt.PreparedKnowledge) == 0 && len(receipt.BacklogItemIDs) == 0 && len(receipt.KnowledgeItemIDs) == 0
}

func (g *GmailIntake) validateDependencies() error {
	if g == nil {
		return errors.New("Gmail intake is unavailable")
	}
	if strings.TrimSpace(g.account) == "" || strings.TrimSpace(g.userID) == "" || !utf8.ValidString(g.account) || !utf8.ValidString(g.userID) || strings.ContainsAny(g.account+g.userID, "\x00\r\n") {
		return errors.New("Gmail account and user are required")
	}
	if g.collector == nil {
		return errors.New("Gmail collector is unavailable")
	}
	if g.receipts == nil {
		return errors.New("Gmail receipt store is unavailable")
	}
	if g.atlas == nil {
		return errors.New("Atlas service is unavailable")
	}
	return nil
}

func (g *GmailIntake) validateRunContext(ctx context.Context) error {
	if g == nil {
		return errors.New("Gmail intake is unavailable")
	}
	scope, ok := domaintool.ToolExecutionScopeFromContext(ctx)
	if !ok {
		return errors.New("trusted Gmail execution scope is required")
	}
	if err := scope.Validate(); err != nil {
		return fmt.Errorf("trusted Gmail execution scope is invalid: %w", err)
	}
	if scope.ActorKind != domaintool.ActorKindAgent || scope.ActorID != "shiro" {
		return errors.New("Gmail intake requires the CORE Shiro agent actor")
	}
	if scope.AuthenticationSource != domaintool.AuthenticationSourceAgentOrchestrator {
		return errors.New("Gmail intake requires an authenticated agent orchestrator")
	}
	if scope.AuthenticatedUserID != g.userID {
		return errors.New("Gmail intake user scope does not match the configured user")
	}
	if !scope.Allows(domaintool.DataScopeUser) {
		return errors.New("Gmail intake requires user data scope")
	}
	if _, err := domainexecution.IdentityFromContext(ctx); err != nil {
		return fmt.Errorf("canonical Gmail execution identity is required: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func (g *GmailIntake) validateReceiptReadContext(ctx context.Context) error {
	if g == nil {
		return errors.New("Gmail intake is unavailable")
	}
	scope, ok := domaintool.ToolExecutionScopeFromContext(ctx)
	if !ok {
		return errors.New("trusted Gmail receipt read scope is required")
	}
	if err := scope.Validate(); err != nil {
		return fmt.Errorf("trusted Gmail receipt read scope is invalid: %w", err)
	}
	if scope.ActorKind != domaintool.ActorKindUser || scope.ActorID != g.userID || scope.AuthenticatedUserID != g.userID {
		return errors.New("Gmail receipt read requires the configured authenticated user")
	}
	if scope.AuthenticationSource != domaintool.AuthenticationSourceHTTP || !scope.Allows(domaintool.DataScopeUser) {
		return errors.New("Gmail receipt read requires authenticated user data scope")
	}
	return ctx.Err()
}

func (g *GmailIntake) processMessage(ctx context.Context, message GmailMessage) (int, string, []string, error) {
	receipt, found, err := g.receipts.Get(ctx, g.account, message.ID)
	if err != nil {
		return 0, "", nil, fmt.Errorf("read Gmail receipt: %w", err)
	}
	if found {
		if err := validateStoredReceipt(receipt, g.account, message); err != nil {
			return 0, "", nil, err
		}
		if err := g.validateReceiptKnowledgeOwner(receipt); err != nil {
			return 0, "", nil, err
		}
		if !isGmailReceiptEligibleForReprocess(receipt) {
			switch receipt.Status {
			case "complete":
				return 0, "complete", append([]string(nil), receipt.BacklogItemIDs...), nil
			case "skipped":
				return 0, "skipped", append([]string(nil), receipt.BacklogItemIDs...), nil
			case "blocked":
				if receipt.PreparedDiary != nil && receipt.Reason == "diary_remote_conflict" && receipt.ArchiveSaved && !receipt.DiarySaved {
					if recovered, recoveryErr := g.recoverLegacyDiaryReceipts(ctx, receipt.PreparedDiary.Diary.Date); recoveryErr != nil {
						return 0, "", nil, recoveryErr
					} else if recovered {
						return 0, "complete", append([]string(nil), receipt.BacklogItemIDs...), nil
					}
				}
				return 0, "blocked", append([]string(nil), receipt.BacklogItemIDs...), nil
			case "prepared":
				created, status, ids, resumeErr := g.resumePrepared(ctx, receipt)
				if resumeErr != nil {
					return created, "", ids, resumeErr
				}
				return created, status, ids, nil
			default:
				return 0, "", nil, fmt.Errorf("Gmail receipt has unsupported status %q", receipt.Status)
			}
		}
	}

	class := classifyGmailSubject(message.Subject)
	switch class {
	case gmailSubjectSkipped:
		receipt = g.newReceipt(ctx, message, "skipped", "subject_not_selected", nil, nil)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return 0, "", nil, fmt.Errorf("save skipped Gmail receipt: %w", err)
		}
		return 0, "skipped", nil, nil
	case gmailSubjectDirect:
		request := directGmailRequest(g.account, message)
		receipt = g.newReceipt(ctx, message, "prepared", "", []appbacklog.IntakeRequest{request}, nil)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return 0, "", nil, fmt.Errorf("save prepared Gmail receipt: %w", err)
		}
		return g.resumePrepared(ctx, receipt)
	case gmailSubjectDaily:
		return g.processDaily(ctx, message)
	case gmailSubjectDiary:
		return g.processDiary(ctx, message)
	default:
		return 0, "", nil, errors.New("unknown Gmail subject classification")
	}
}

func (g *GmailIntake) processDaily(ctx context.Context, message GmailMessage) (int, string, []string, error) {
	if g.evaluator == nil {
		return 0, "", nil, &GmailBriefEvaluatorUnavailableError{Reason: "daily brief evaluator is not wired"}
	}
	snapshot, err := g.atlasSnapshot(ctx)
	if err != nil {
		return 0, "", nil, fmt.Errorf("build Atlas snapshot: %w", err)
	}
	evaluation, err := g.evaluator.EvaluateBrief(ctx, message, snapshot)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, ErrGmailBriefEvaluatorUnavailable) || errors.Is(err, ErrGmailBriefRetryable) {
			if ctx.Err() != nil {
				return 0, "", nil, ctx.Err()
			}
			return 0, "", nil, err
		}
		receipt := g.newReceipt(ctx, message, "blocked", sanitizeReason(evaluation.Reason, "evaluator_error"), nil, nil)
		if saveErr := g.receipts.Save(ctx, receipt); saveErr != nil {
			return 0, "", nil, fmt.Errorf("save blocked Gmail receipt: %w", saveErr)
		}
		return 0, "blocked", nil, nil
	}

	status := strings.ToLower(strings.TrimSpace(evaluation.Status))
	safeReason := sanitizeReason(evaluation.Reason, "evaluator_result")
	switch status {
	case "skipped":
		if err := validateGmailTopicOutcomes(evaluation.TopicOutcomes); err != nil {
			receipt := g.newReceipt(ctx, message, "blocked", "invalid_topic_outcomes", nil, nil)
			if saveErr := g.receipts.Save(ctx, receipt); saveErr != nil {
				return 0, "", nil, fmt.Errorf("save blocked Gmail receipt: %w", saveErr)
			}
			return 0, "blocked", nil, nil
		}
		if len(evaluation.Proposals) != 0 || len(evaluation.KnowledgeProposals) != 0 {
			receipt := g.newReceipt(ctx, message, "blocked", "skipped_evaluator_returned_outputs", nil, nil)
			if saveErr := g.receipts.Save(ctx, receipt); saveErr != nil {
				return 0, "", nil, fmt.Errorf("save blocked Gmail receipt: %w", saveErr)
			}
			return 0, "blocked", nil, nil
		}
		receipt := g.newReceipt(ctx, message, "skipped", safeReason, nil, nil)
		receipt.TopicOutcomes = cloneGmailTopicOutcomes(evaluation.TopicOutcomes)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return 0, "", nil, fmt.Errorf("save skipped Gmail receipt: %w", err)
		}
		return 0, "skipped", nil, nil
	case "blocked":
		if err := validateGmailTopicOutcomes(evaluation.TopicOutcomes); err != nil {
			receipt := g.newReceipt(ctx, message, "blocked", "invalid_topic_outcomes", nil, nil)
			if saveErr := g.receipts.Save(ctx, receipt); saveErr != nil {
				return 0, "", nil, fmt.Errorf("save blocked Gmail receipt: %w", saveErr)
			}
			return 0, "blocked", nil, nil
		}
		receipt := g.newReceipt(ctx, message, "blocked", safeReason, nil, nil)
		receipt.TopicOutcomes = cloneGmailTopicOutcomes(evaluation.TopicOutcomes)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return 0, "", nil, fmt.Errorf("save blocked Gmail receipt: %w", err)
		}
		return 0, "blocked", nil, nil
	case "verified":
		if err := validateGmailTopicOutcomes(evaluation.TopicOutcomes); err != nil {
			receipt := g.newReceipt(ctx, message, "blocked", "invalid_topic_outcomes", nil, nil)
			if saveErr := g.receipts.Save(ctx, receipt); saveErr != nil {
				return 0, "", nil, fmt.Errorf("save blocked Gmail receipt: %w", saveErr)
			}
			return 0, "blocked", nil, nil
		}
		prepared, validationErr := g.prepareProposals(message, evaluation.Proposals)
		if validationErr != nil {
			receipt := g.newReceipt(ctx, message, "blocked", sanitizeReason(evaluation.Reason, "invalid_evaluator_result"), nil, nil)
			if saveErr := g.receipts.Save(ctx, receipt); saveErr != nil {
				return 0, "", nil, fmt.Errorf("save blocked Gmail receipt: %w", saveErr)
			}
			return 0, "blocked", nil, nil
		}
		preparedKnowledge, knowledgeErr := g.prepareKnowledgeProposals(message, evaluation.KnowledgeProposals)
		if knowledgeErr != nil {
			receipt := g.newReceipt(ctx, message, "blocked", "invalid_knowledge_evaluator_result", nil, nil)
			if saveErr := g.receipts.Save(ctx, receipt); saveErr != nil {
				return 0, "", nil, fmt.Errorf("save blocked Gmail receipt: %w", saveErr)
			}
			return 0, "blocked", nil, nil
		}
		if len(prepared) == 0 && len(preparedKnowledge) == 0 {
			receipt := g.newReceipt(ctx, message, "skipped", safeReason, nil, nil)
			receipt.TopicOutcomes = cloneGmailTopicOutcomes(evaluation.TopicOutcomes)
			if err := g.receipts.Save(ctx, receipt); err != nil {
				return 0, "", nil, fmt.Errorf("save skipped Gmail receipt: %w", err)
			}
			return 0, "skipped", nil, nil
		}
		receipt := g.newReceipt(ctx, message, "prepared", safeReason, prepared, nil)
		receipt.PreparedKnowledge = cloneGmailPreparedKnowledge(preparedKnowledge)
		receipt.TopicOutcomes = cloneGmailTopicOutcomes(evaluation.TopicOutcomes)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return 0, "", nil, fmt.Errorf("save prepared Gmail receipt: %w", err)
		}
		return g.resumePrepared(ctx, receipt)
	default:
		receipt := g.newReceipt(ctx, message, "blocked", "invalid_evaluator_status", nil, nil)
		if saveErr := g.receipts.Save(ctx, receipt); saveErr != nil {
			return 0, "", nil, fmt.Errorf("save blocked Gmail receipt: %w", saveErr)
		}
		return 0, "blocked", nil, nil
	}
}

func (g *GmailIntake) processDiary(ctx context.Context, message GmailMessage) (int, string, []string, error) {
	parsed, err := parseGmailDiary(message)
	if err != nil {
		receipt := g.newReceipt(ctx, message, "blocked", "diary_source_invalid", nil, nil)
		if saveErr := g.receipts.Save(ctx, receipt); saveErr != nil {
			return 0, "", nil, fmt.Errorf("save blocked diary receipt: %w", saveErr)
		}
		return 0, "blocked", nil, nil
	}
	if !strings.EqualFold(g.account, "nyukimin0811@gmail.com") {
		return 0, "", nil, errors.New("Lumina diary intake requires its configured native Gmail account")
	}
	if g.archiveWriter == nil {
		return 0, "", nil, errors.New("personal archive writer unavailable")
	}
	if g.diaryWriter == nil {
		return 0, "", nil, errors.New("BOARD diary writer unavailable")
	}
	locator := gmailLocator(g.account, message.ID)
	sourceKey := locator
	hash := sha256.Sum256([]byte(sourceKey))
	createdAt, err := time.Parse(time.RFC3339Nano, message.ReceivedAt)
	if err != nil {
		return 0, "", nil, errors.New("diary received timestamp is invalid")
	}
	entry := domainkm.PersonalArchiveEntry{EntryID: "gmail_diary_" + hex.EncodeToString(hash[:]), UserID: g.userID, SourceRef: locator, Title: message.Subject, SourceKind: "lumina_diary_email", AuthorID: "lumina", DiaryDate: parsed.Date, OriginalText: message.Text, Protected: true, CreatedAt: createdAt.UTC()}
	prepared := GmailPreparedDiary{SourceKey: sourceKey, Archive: entry, Diary: GmailDiary{ActorID: "lumina", Date: parsed.Date, Revision: 1, Body: parsed.Body, Reflection: parsed.Reflection}}
	receipt := g.newReceipt(ctx, message, "prepared", "", nil, nil)
	receipt.PolicyRevision = "gmail-diary-publication-v1"
	receipt.PreparedDiary = &prepared
	if err := g.receipts.Save(ctx, receipt); err != nil {
		return 0, "", nil, fmt.Errorf("save prepared diary receipt: %w", err)
	}
	return g.resumePreparedDiary(ctx, receipt)
}

func (g *GmailIntake) atlasSnapshot(ctx context.Context) ([]string, error) {
	items, err := g.atlas.List(ctx, 0)
	if err != nil {
		return nil, err
	}
	snapshot := make([]string, 0, len(items))
	used := 0
	for _, item := range items {
		entry := fmt.Sprintf("id: %s\nconcept_state: %s\ndelivery_state: %s\nowner_module: %s\naffected_modules: %s\ntitle: %s\npurpose: %s\nbody: %s", item.BacklogItemID, item.ConceptState, item.DeliveryState, item.OwnerModule, strings.Join(item.AffectedModules, ", "), strings.TrimSpace(item.Title), strings.TrimSpace(item.Purpose), strings.TrimSpace(item.Body))
		if used >= maxGmailSnapshotBytes {
			break
		}
		remaining := maxGmailSnapshotBytes - used
		entry = truncateUTF8(entry, remaining)
		if entry == "" {
			break
		}
		snapshot = append(snapshot, entry)
		used += len([]byte(entry))
	}
	return snapshot, nil
}

func (g *GmailIntake) prepareProposals(message GmailMessage, proposals []appbacklog.IntakeRequest) ([]appbacklog.IntakeRequest, error) {
	if len(proposals) > maxGmailProposals {
		return nil, errors.New("Gmail evaluator proposal bound exceeded")
	}
	if len(proposals) == 0 {
		return nil, nil
	}
	prepared := make([]appbacklog.IntakeRequest, 0, len(proposals))
	for index, proposal := range proposals {
		if strings.TrimSpace(proposal.Title) == "" || strings.TrimSpace(proposal.Purpose) == "" || strings.TrimSpace(proposal.Body) == "" || !hasNonEmptyAcceptance(proposal.AcceptanceCriteria) {
			return nil, errors.New("Gmail evaluator proposal is incomplete")
		}
		if !utf8.ValidString(proposal.Title) || !utf8.ValidString(proposal.Purpose) || !utf8.ValidString(proposal.Body) {
			return nil, errors.New("Gmail evaluator proposal is not valid UTF-8")
		}
		if len([]byte(proposal.Body)) > maxGmailTextBytes {
			return nil, errors.New("Gmail evaluator proposal body is too large")
		}
		for _, criterion := range proposal.AcceptanceCriteria {
			if !utf8.ValidString(criterion) || strings.TrimSpace(criterion) == "" || len([]byte(criterion)) > maxGmailTextBytes {
				return nil, errors.New("Gmail evaluator acceptance criterion is invalid")
			}
		}
		if err := appbacklog.ValidateSpecificationRefs(proposal.SpecificationRefs); err != nil {
			return nil, err
		}
		refs, err := g.sanitizeEvaluatorSourceRefs(message, proposal.SourceRefs)
		if err != nil {
			return nil, err
		}
		locator := gmailLocator(g.account, message.ID) + "#topic=" + strconv.Itoa(index+1)
		refs = append([]domainbacklog.SourceRef{gmailSourceRef(message, locator)}, refs...)
		proposal.BacklogItemID = ""
		proposal.Owner = "shiro"
		proposal.OwnerModule = domainbacklog.LifecycleOwnerModule
		proposal.Source = gmailLocator(g.account, message.ID)
		proposal.SourceRefs = refs
		proposal.Reason = ""
		proposal.AcceptanceCriteria = cleanAcceptance(proposal.AcceptanceCriteria)
		prepared = append(prepared, cloneIntakeRequest(proposal))
	}
	return prepared, nil
}

func (g *GmailIntake) sanitizeEvaluatorSourceRefs(_ GmailMessage, refs []domainbacklog.SourceRef) ([]domainbacklog.SourceRef, error) {
	if len(refs) == 0 {
		return nil, errors.New("Gmail evaluator proposal requires fetched web evidence")
	}
	cleaned := make([]domainbacklog.SourceRef, 0, len(refs))
	for _, ref := range refs {
		if ref.Type != "web" {
			return nil, errors.New("Gmail evaluator source reference type is invalid")
		}
		if ref.Strength != "primary" && ref.Strength != "secondary" {
			return nil, errors.New("Gmail evaluator source reference strength is invalid")
		}
		locator := strings.TrimSpace(ref.Locator)
		if _, err := modulewebgather.NormalizeURL(locator, false); err != nil || strings.ContainsAny(locator, "\x00\r\n") {
			return nil, errors.New("Gmail evaluator source reference is unsafe")
		}
		hash, err := normalizedSHA256(ref.ContentHash)
		if err != nil {
			return nil, errors.New("Gmail evaluator source reference hash is invalid")
		}
		captured := strings.TrimSpace(ref.CapturedAt)
		if captured == "" {
			return nil, errors.New("Gmail evaluator source reference timestamp is required")
		}
		if _, err := time.Parse(time.RFC3339Nano, captured); err != nil {
			return nil, errors.New("Gmail evaluator source reference timestamp is invalid")
		}
		summary := sanitizeSourceSummary(ref.RawOrSummary)
		cleaned = append(cleaned, domainbacklog.SourceRef{
			Type:         "web",
			Locator:      locator,
			Strength:     ref.Strength,
			ContentHash:  hash,
			CapturedAt:   captured,
			RawOrSummary: summary,
		})
	}
	return cleaned, nil
}

func (g *GmailIntake) resumePrepared(ctx context.Context, receipt GmailReceipt) (int, string, []string, error) {
	if receipt.PreparedDiary != nil {
		return g.resumePreparedDiary(ctx, receipt)
	}
	if (len(receipt.Prepared) == 0 && len(receipt.PreparedKnowledge) == 0) || len(receipt.Prepared) > maxGmailProposals || len(receipt.PreparedKnowledge) > maxGmailKnowledgeItems {
		return 0, "", nil, errors.New("prepared Gmail receipt has invalid requests")
	}
	if err := ValidateGmailReceipt(receipt); err != nil {
		return 0, "", nil, fmt.Errorf("prepared Gmail receipt is invalid: %w", err)
	}
	if receipt.Account != g.account || receipt.Status != "prepared" {
		return 0, "", nil, errors.New("prepared Gmail receipt does not match the configured account or status")
	}
	if err := g.validateReceiptKnowledgeOwner(receipt); err != nil {
		return 0, "", nil, err
	}
	identity, err := domainexecution.IdentityFromContext(ctx)
	if err != nil {
		return 0, "", nil, fmt.Errorf("canonical Gmail execution identity is required: %w", err)
	}
	// A prepared receipt may be resumed by a later heartbeat execution. Keep
	// the original preparation identity for provenance, while making the
	// current attempt identity explicit before any Atlas write can occur.
	receipt.TaskID = string(identity.TaskID)
	receipt.RunID = string(identity.RunID)
	receipt.TraceID = string(identity.TraceID)
	receipt.Status = "prepared"
	receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
	if err := g.receipts.Save(ctx, receipt); err != nil {
		return 0, "", nil, fmt.Errorf("save Gmail receipt resume identity: %w", err)
	}
	ids := append([]string(nil), receipt.BacklogItemIDs...)
	created := 0
	for _, request := range receipt.Prepared {
		if err := ctx.Err(); err != nil {
			return created, "", ids, err
		}
		result, err := g.atlas.Intake(ctx, cloneIntakeRequest(request))
		if err != nil {
			return created, "", ids, fmt.Errorf("Atlas Gmail intake failed: %w", err)
		}
		if result.BacklogItemID != "" {
			ids = appendUniqueStrings(ids, []string{string(result.BacklogItemID)})
		}
		if !result.Duplicate {
			created++
		}
		receipt.BacklogItemIDs = append([]string(nil), ids...)
		receipt.Status = "prepared"
		receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return created, "", ids, fmt.Errorf("save Gmail receipt progress: %w", err)
		}

		// Intake initially creates RADAR. Existing CANDIDATE/ADOPTED/
		// DEFERRED/REJECTED records are preserved exactly as returned.
		if result.Item.ConceptState == domainbacklog.ConceptRadar {
			candidate, err := g.atlas.Candidate(ctx, string(result.BacklogItemID))
			if err != nil {
				return created, "", ids, fmt.Errorf("promote Atlas Gmail item to candidate: %w", err)
			}
			ids = appendUniqueStrings(ids, []string{string(candidate.BacklogItemID)})
			receipt.BacklogItemIDs = append([]string(nil), ids...)
			receipt.Status = "prepared"
			receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
			if err := g.receipts.Save(ctx, receipt); err != nil {
				return created, "", ids, fmt.Errorf("save Gmail candidate progress: %w", err)
			}
		}
	}
	for _, prepared := range receipt.PreparedKnowledge {
		if err := ctx.Err(); err != nil {
			return created, "", ids, err
		}
		if containsString(receipt.KnowledgeItemIDs, prepared.Item.ItemID) {
			continue
		}
		if g.knowledgeWriter == nil {
			return created, "", ids, &GmailKnowledgeWriterUnavailableError{Reason: "prepared daily brief requires Knowledge persistence"}
		}
		reused, err := g.knowledgeWriter.SaveNewsKnowledgeItemWithReceipt(ctx, cloneNewsKnowledgeItem(prepared.Item), prepared.SourceKey, receipt.ActorID)
		if err != nil {
			return created, "", ids, fmt.Errorf("Knowledge Gmail intake failed: %w", err)
		}
		receipt.KnowledgeItemIDs = appendUniqueStrings(receipt.KnowledgeItemIDs, []string{prepared.Item.ItemID})
		receipt.Status = "prepared"
		receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return created, "", ids, fmt.Errorf("save Gmail Knowledge progress: %w", err)
		}
		if !reused {
			created++
		}
	}
	receipt.Status = "complete"
	receipt.BacklogItemIDs = append([]string(nil), ids...)
	receipt.KnowledgeItemIDs = append([]string(nil), receipt.KnowledgeItemIDs...)
	receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
	if err := g.receipts.Save(ctx, receipt); err != nil {
		return created, "", ids, fmt.Errorf("save completed Gmail receipt: %w", err)
	}
	return created, "complete", ids, nil
}

func (g *GmailIntake) resumePreparedDiary(ctx context.Context, receipt GmailReceipt) (int, string, []string, error) {
	createdCount := 0
	if receipt.PreparedDiary == nil {
		return 0, "", nil, errors.New("prepared Gmail diary is missing")
	}
	if g.archiveWriter == nil || g.diaryWriter == nil {
		return 0, "", nil, errors.New("Gmail diary persistence writer unavailable")
	}
	if err := ValidateGmailReceipt(receipt); err != nil {
		return 0, "", nil, fmt.Errorf("prepared Gmail diary receipt is invalid: %w", err)
	}
	if receipt.Account != g.account {
		return 0, "", nil, errors.New("prepared diary receipt does not match the configured account")
	}
	if strings.TrimSpace(g.userID) == "" || receipt.PreparedDiary.Archive.UserID != g.userID {
		return 0, "", nil, errors.New("prepared Gmail diary archive user does not match the configured owner")
	}
	if receipt.Status != "prepared" {
		return 0, "", nil, errors.New("prepared diary receipt status is invalid")
	}
	identity, err := domainexecution.IdentityFromContext(ctx)
	if err != nil {
		return 0, "", nil, fmt.Errorf("canonical Gmail execution identity is required: %w", err)
	}
	receipt.TaskID, receipt.RunID, receipt.TraceID = string(identity.TaskID), string(identity.RunID), string(identity.TraceID)
	receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
	if err := g.receipts.Save(ctx, receipt); err != nil {
		return 0, "", nil, fmt.Errorf("save diary resume identity: %w", err)
	}
	prepared := receipt.PreparedDiary
	if err := ctx.Err(); err != nil {
		return 0, "", nil, err
	}
	if !receipt.ArchiveSaved {
		if _, err := g.archiveWriter.SavePersonalArchiveEntryWithReceipt(ctx, prepared.Archive, prepared.SourceKey, receipt.ActorID); err != nil {
			return 0, "", nil, fmt.Errorf("save private diary archive: %w", err)
		}
		receipt.ArchiveSaved = true
		receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return 0, "", nil, fmt.Errorf("checkpoint diary archive: %w", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, "", nil, err
	}
	if err := g.resolvePendingDiaryPublicationIntents(ctx); err != nil {
		return 0, "", nil, fmt.Errorf("resolve pending diary publication before source: %w", err)
	}
	if latest, found, err := g.receipts.Get(ctx, g.account, receipt.Message.ID); err != nil {
		return 0, "", nil, fmt.Errorf("reload diary receipt after pending publication recovery: %w", err)
	} else if found && latest.DiarySaved {
		return 0, "complete", nil, nil
	}
	if pending, err := g.hasPendingDiaryPublicationForDate(ctx, prepared.Diary.Date); err != nil {
		return 0, "", nil, err
	} else if pending {
		return 0, "blocked", nil, nil
	}
	if !receipt.DiarySaved {
		if _, err := g.recoverLegacyDiaryReceipts(ctx, prepared.Diary.Date); err != nil {
			return 0, "", nil, err
		}
		if receipt.PreparedDiary.PublicationIntent == nil {
			recovered, err := g.recoverPreparedDiaryReadback(ctx, receipt)
			if err != nil {
				return 0, "", nil, err
			}
			if recovered {
				return 0, "complete", nil, nil
			}
		}
		stored, found, err := g.receipts.Get(ctx, g.account, receipt.Message.ID)
		if err != nil {
			return 0, "", nil, fmt.Errorf("reload diary receipt after recovery: %w", err)
		}
		if found && stored.DiarySaved {
			receipt = stored
		} else {
			if receipt.PreparedDiary.PublicationIntent == nil {
				intent, err := g.buildDiaryPublicationIntent(ctx, receipt)
				if err != nil {
					if errors.Is(err, errGmailDiaryPayloadTooLarge) {
						return g.blockPreparedDiary(ctx, receipt, "diary_publication_payload_too_large", "checkpoint oversized diary publication")
					}
					if errors.Is(err, errGmailDiaryRemoteConflict) {
						return g.blockPreparedDiary(ctx, receipt, "diary_remote_conflict", "checkpoint BOARD diary conflict")
					}
					return 0, "", nil, err
				}
				receipt.PreparedDiary.PublicationIntent = intent
				receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
				if err := g.receipts.Save(ctx, receipt); err != nil {
					return 0, "", nil, fmt.Errorf("persist BOARD diary publication intent: %w", err)
				}
			}
			created, status, err := g.resolveDiaryPublicationIntent(ctx, receipt)
			if err != nil {
				return created, "", nil, err
			}
			createdCount += created
			if status != "complete" {
				return created, status, nil, nil
			}
			stored, found, err = g.receipts.Get(ctx, g.account, receipt.Message.ID)
			if err != nil || !found {
				return created, "", nil, errors.New("completed diary receipt could not be reloaded")
			}
			receipt = stored
			if created > 0 {
				receipt.Status = "complete"
			}
		}
	}
	if receipt.Status != "complete" {
		receipt.Status, receipt.Reason = "complete", ""
		receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return 0, "", nil, fmt.Errorf("complete diary receipt: %w", err)
		}
	}
	return createdCount, "complete", nil, nil
}

func (g *GmailIntake) blockPreparedDiary(ctx context.Context, receipt GmailReceipt, reason, operation string) (int, string, []string, error) {
	receipt.Status, receipt.Reason = "blocked", reason
	receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
	if err := g.receipts.Save(ctx, receipt); err != nil {
		return 0, "", nil, fmt.Errorf("%s: %w", operation, err)
	}
	return 0, "blocked", nil, nil
}

func (g *GmailIntake) recoverPreparedDiaryReadback(ctx context.Context, receipt GmailReceipt) (bool, error) {
	if receipt.PreparedDiary == nil || !receipt.ArchiveSaved || receipt.PreparedDiary.PublicationIntent != nil {
		return false, nil
	}
	date := receipt.PreparedDiary.Diary.Date
	all, err := g.receipts.ListDiaryReceipts(ctx, g.account, date)
	if err != nil {
		return false, fmt.Errorf("list old-format diary sources: %w", err)
	}
	accepted := make([]GmailReceipt, 0, len(all))
	for _, candidate := range all {
		if err := g.validateDiarySourceScope(candidate); err != nil {
			return false, err
		}
		if candidate.Message.ID == receipt.Message.ID {
			continue
		}
		if candidate.Status == "blocked" && candidate.ArchiveSaved &&
			(candidate.Reason == "diary_remote_conflict" || candidate.Reason == "diary_publication_payload_too_large") {
			return false, nil
		}
		if candidate.Status == "complete" && candidate.DiarySaved {
			accepted = append(accepted, candidate)
		}
	}
	accepted = append(accepted, receipt)
	target, _, err := composeDiaryReceipts(accepted)
	if err != nil {
		if errors.Is(err, errGmailDiaryPayloadTooLarge) {
			return false, nil
		}
		return false, err
	}
	remote, found, err := g.diaryWriter.GetDiary(ctx, date)
	if err != nil {
		return false, fmt.Errorf("read BOARD diary for old-format receipt recovery: %w", err)
	}
	if !found || remote.Revision < 1 || !sameDiaryContent(remote, target) {
		return false, nil
	}
	if _, err := g.ackDiaryIntent(ctx, receipt); err != nil {
		return false, err
	}
	return true, nil
}

func diaryPublicationSource(receipt GmailReceipt) GmailDiaryPublicationSource {
	return GmailDiaryPublicationSource{MessageID: receipt.Message.ID, ContentHash: strings.ToLower(receipt.Message.ContentHash), ReceivedAt: receipt.Message.ReceivedAt}
}

func composeDiaryReceipts(receipts []GmailReceipt) (GmailDiary, []GmailDiaryPublicationSource, error) {
	if len(receipts) == 0 || len(receipts) > 1024 {
		return GmailDiary{}, nil, errors.New("diary publication source count is invalid")
	}
	sort.Slice(receipts, func(i, j int) bool {
		left, _ := time.Parse(time.RFC3339Nano, receipts[i].Message.ReceivedAt)
		right, _ := time.Parse(time.RFC3339Nano, receipts[j].Message.ReceivedAt)
		if !left.Equal(right) {
			return left.Before(right)
		}
		return receipts[i].Message.ID < receipts[j].Message.ID
	})
	if receipts[0].PreparedDiary == nil {
		return GmailDiary{}, nil, errors.New("diary publication source is not prepared")
	}
	first := receipts[0].PreparedDiary.Diary
	body, reflection := make([]string, 0, len(receipts)), make([]string, 0, len(receipts))
	sources := make([]GmailDiaryPublicationSource, 0, len(receipts))
	zone := time.FixedZone("JST", 9*60*60)
	for index, receipt := range receipts {
		if receipt.PreparedDiary == nil || receipt.PreparedDiary.Diary.Date != first.Date || receipt.PreparedDiary.Diary.ActorID != first.ActorID {
			return GmailDiary{}, nil, errors.New("diary publication sources do not share an identity")
		}
		parsed, err := parseGmailDiary(receipt.Message)
		if err != nil {
			return GmailDiary{}, nil, err
		}
		if len(receipts) == 1 {
			body, reflection = append(body, parsed.Body), append(reflection, parsed.Reflection)
		} else {
			received, err := time.Parse(time.RFC3339Nano, receipt.Message.ReceivedAt)
			if err != nil {
				return GmailDiary{}, nil, err
			}
			header := fmt.Sprintf("【メール%d／受信: %s JST】", index+1, received.In(zone).Format("2006-01-02 15:04:05"))
			body = append(body, header+"\n"+parsed.Body)
			reflection = append(reflection, header+"\n"+parsed.Reflection)
		}
		sources = append(sources, diaryPublicationSource(receipt))
	}
	target := GmailDiary{ActorID: first.ActorID, Date: first.Date, Body: strings.Join(body, "\n\n"), Reflection: strings.Join(reflection, "\n\n")}
	if len(target.Body)+len(target.Reflection) > maxGmailDiaryCombinedTextBytes {
		return GmailDiary{}, nil, errGmailDiaryPayloadTooLarge
	}
	return target, sources, nil
}

func sameDiary(left, right GmailDiary) bool {
	return left.ActorID == right.ActorID && left.Date == right.Date && left.Revision == right.Revision && left.Body == right.Body && left.Reflection == right.Reflection
}

func sameDiaryContent(left, right GmailDiary) bool {
	return left.ActorID == right.ActorID && left.Date == right.Date && left.Body == right.Body && left.Reflection == right.Reflection
}

func (g *GmailIntake) buildDiaryPublicationIntent(ctx context.Context, receipt GmailReceipt) (*GmailDiaryPublicationIntent, error) {
	all, err := g.receipts.ListDiaryReceipts(ctx, g.account, receipt.PreparedDiary.Diary.Date)
	if err != nil {
		return nil, fmt.Errorf("list same-date diary receipts: %w", err)
	}
	accepted := make([]GmailReceipt, 0, len(all))
	for _, candidate := range all {
		if err := g.validateDiarySourceScope(candidate); err != nil {
			return nil, err
		}
		if candidate.Message.ID != receipt.Message.ID && candidate.ArchiveSaved && candidate.Status == "blocked" && candidate.PreparedDiary.PublicationIntent == nil {
			switch candidate.Reason {
			case "diary_publication_payload_too_large":
				return nil, errGmailDiaryPayloadTooLarge
			case "diary_remote_conflict":
				return nil, errGmailDiaryRemoteConflict
			}
		}
		if candidate.Message.ID != receipt.Message.ID && candidate.DiarySaved && candidate.Status == "complete" {
			accepted = append(accepted, candidate)
		}
	}
	var baseline *GmailDiary
	var baselineContent *GmailDiary
	if len(accepted) > 0 {
		baselineDiary, _, err := composeDiaryReceipts(accepted)
		if err != nil {
			return nil, err
		}
		baselineContent = &baselineDiary
	}
	accepted = append(accepted, receipt)
	target, sources, err := composeDiaryReceipts(accepted)
	if err != nil {
		return nil, err
	}
	remote, found, err := g.diaryWriter.GetDiary(ctx, target.Date)
	if err != nil {
		return nil, fmt.Errorf("read BOARD diary before pinning publication revision: %w", err)
	}
	if baselineContent == nil {
		if found {
			return nil, errGmailDiaryRemoteConflict
		}
		target.Revision = 1
	} else {
		if !found || !sameDiaryContent(remote, *baselineContent) {
			return nil, errGmailDiaryRemoteConflict
		}
		if remote.Revision <= 0 || remote.Revision == int(^uint(0)>>1) {
			return nil, errors.New("BOARD diary revision cannot be advanced")
		}
		baselineCopy := remote
		baseline = &baselineCopy
		target.Revision = remote.Revision + 1
	}
	return &GmailDiaryPublicationIntent{Baseline: baseline, Target: target, Sources: sources}, nil
}

func (g *GmailIntake) resolvePendingDiaryPublicationIntents(ctx context.Context) error {
	if g == nil || g.receipts == nil || g.diaryWriter == nil {
		return nil
	}
	pending, err := g.receipts.ListPendingDiaryPublicationIntents(ctx, g.account)
	if err != nil {
		return err
	}
	identity, err := domainexecution.IdentityFromContext(ctx)
	if err != nil {
		return fmt.Errorf("canonical Gmail execution identity is required: %w", err)
	}
	for _, receipt := range pending {
		if err := g.validateDiarySourceScope(receipt); err != nil {
			return err
		}
		receipt.TaskID, receipt.RunID, receipt.TraceID = string(identity.TaskID), string(identity.RunID), string(identity.TraceID)
		receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return fmt.Errorf("save pending diary recovery identity: %w", err)
		}
		if _, _, err := g.resolveDiaryPublicationIntent(ctx, receipt); err != nil {
			return err
		}
	}
	return nil
}

func (g *GmailIntake) hasPendingDiaryPublicationForDate(ctx context.Context, date string) (bool, error) {
	pending, err := g.receipts.ListPendingDiaryPublicationIntents(ctx, g.account)
	if err != nil {
		return false, fmt.Errorf("list pending diary publications: %w", err)
	}
	for _, receipt := range pending {
		if err := g.validateDiarySourceScope(receipt); err != nil {
			return false, err
		}
		if receipt.PreparedDiary.Diary.Date == date {
			return true, nil
		}
	}
	return false, nil
}

func (g *GmailIntake) resolveDiaryPublicationIntent(ctx context.Context, receipt GmailReceipt) (int, string, error) {
	if err := g.validateDiarySourceScope(receipt); err != nil {
		return 0, "", err
	}
	intent := receipt.PreparedDiary.PublicationIntent
	if intent == nil {
		return 0, "", errors.New("diary publication intent is missing")
	}
	if err := ctx.Err(); err != nil {
		return 0, "", err
	}
	if err := g.validateDiaryIntentMembership(ctx, receipt, *intent); err != nil {
		return 0, "", err
	}
	remote, found, err := g.diaryWriter.GetDiary(ctx, intent.Target.Date)
	if err != nil {
		return 0, "", fmt.Errorf("read BOARD diary publication state: %w", err)
	}
	if sameDiary(remote, intent.Target) && found {
		status, err := g.ackDiaryIntent(ctx, receipt)
		return 0, status, err
	}
	baselineMatches := (!found && intent.Baseline == nil) || (found && intent.Baseline != nil && sameDiary(remote, *intent.Baseline))
	if !baselineMatches {
		receipt.Status, receipt.Reason = "blocked", "diary_remote_conflict"
		receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return 0, "", fmt.Errorf("checkpoint BOARD diary conflict: %w", err)
		}
		return 0, "blocked", nil
	}
	if err := ctx.Err(); err != nil {
		return 0, "", err
	}
	if _, err := g.diaryWriter.PutDiary(ctx, intent.Target); err != nil {
		return 0, "", fmt.Errorf("write BOARD diary target: %w", err)
	}
	status, err := g.ackDiaryIntent(ctx, receipt)
	created := 0
	if intent.Baseline == nil {
		created = 1
	}
	return created, status, err
}

func (g *GmailIntake) ackDiaryIntent(ctx context.Context, receipt GmailReceipt) (string, error) {
	// Once GET has established the exact target, source receipts themselves are
	// sufficient to reproduce the next baseline. Dropping the optional intent
	// keeps ACKed receipts readable by the previous strict JSON decoder.
	receipt.PreparedDiary.PublicationIntent = nil
	receipt.DiarySaved, receipt.Status, receipt.Reason = true, "complete", ""
	receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
	if err := g.receipts.Save(ctx, receipt); err != nil {
		return "", fmt.Errorf("checkpoint BOARD diary acknowledgment: %w", err)
	}
	return "complete", nil
}

func (g *GmailIntake) validateDiaryIntentMembership(ctx context.Context, receipt GmailReceipt, intent GmailDiaryPublicationIntent) error {
	all, err := g.receipts.ListDiaryReceipts(ctx, g.account, intent.Target.Date)
	if err != nil {
		return fmt.Errorf("list publication source membership: %w", err)
	}
	byID := make(map[string]GmailReceipt, len(all))
	for _, candidate := range all {
		if err := g.validateDiarySourceScope(candidate); err != nil {
			return err
		}
		byID[candidate.Message.ID] = candidate
	}
	members := make([]GmailReceipt, 0, len(intent.Sources))
	for _, source := range intent.Sources {
		candidate, found := byID[source.MessageID]
		if !found || !strings.EqualFold(candidate.Message.ContentHash, source.ContentHash) || candidate.Message.ReceivedAt != source.ReceivedAt || candidate.PreparedDiary == nil || !candidate.ArchiveSaved {
			return errors.New("diary publication source membership changed")
		}
		if err := ValidateGmailReceipt(candidate); err != nil {
			return fmt.Errorf("diary publication source receipt is invalid: %w", err)
		}
		members = append(members, candidate)
	}
	memberIDs := make(map[string]struct{}, len(intent.Sources))
	for _, source := range intent.Sources {
		memberIDs[source.MessageID] = struct{}{}
	}
	for _, candidate := range all {
		if candidate.DiarySaved && candidate.Status == "complete" {
			if _, included := memberIDs[candidate.Message.ID]; !included {
				return errors.New("diary publication intent omitted an acknowledged source")
			}
		}
	}
	composed, sources, err := composeDiaryReceipts(members)
	if err != nil {
		return err
	}
	composed.Revision = intent.Target.Revision
	if !sameDiary(composed, intent.Target) || len(sources) != len(intent.Sources) {
		return errors.New("diary publication target does not match its source set")
	}
	baselineReceipts := make([]GmailReceipt, 0, len(members))
	for _, candidate := range members {
		if candidate.Message.ID != receipt.Message.ID && candidate.DiarySaved && candidate.Status == "complete" {
			baselineReceipts = append(baselineReceipts, candidate)
		}
	}
	if intent.Baseline == nil {
		if len(baselineReceipts) != 0 {
			return errors.New("diary publication baseline omitted acknowledged sources")
		}
		return nil
	}
	if len(baselineReceipts) == 0 {
		return errors.New("diary publication baseline has no acknowledged sources")
	}
	baseline, _, err := composeDiaryReceipts(baselineReceipts)
	if err != nil {
		return err
	}
	baseline.Revision = intent.Baseline.Revision
	if intent.Target.Revision != intent.Baseline.Revision+1 {
		return errors.New("diary publication target revision does not follow its baseline")
	}
	if !sameDiary(baseline, *intent.Baseline) {
		return errors.New("diary publication baseline does not match acknowledged sources")
	}
	return nil
}

func (g *GmailIntake) recoverLegacyDiaryReceipts(ctx context.Context, date string) (bool, error) {
	all, err := g.receipts.ListDiaryReceipts(ctx, g.account, date)
	if err != nil {
		return false, fmt.Errorf("list legacy diary receipts: %w", err)
	}
	legacy := make([]GmailReceipt, 0)
	for _, receipt := range all {
		if err := g.validateDiarySourceScope(receipt); err != nil {
			return false, err
		}
		if receipt.Status == "blocked" && receipt.Reason == "diary_remote_conflict" && receipt.ArchiveSaved && !receipt.DiarySaved && receipt.PreparedDiary.PublicationIntent == nil {
			legacy = append(legacy, receipt)
		}
	}
	if len(legacy) == 0 {
		return false, nil
	}
	sources := make([]GmailReceipt, 0, len(all))
	for _, receipt := range all {
		if receipt.ArchiveSaved && (receipt.DiarySaved || receipt.Status == "complete" || receipt.Status == "blocked") {
			sources = append(sources, receipt)
		}
	}
	target, _, err := composeDiaryReceipts(sources)
	if err != nil {
		return false, err
	}
	remote, found, err := g.diaryWriter.GetDiary(ctx, date)
	if err != nil {
		return false, fmt.Errorf("read owner-resolved BOARD diary: %w", err)
	}
	if !found || remote.Revision < 1 || !sameDiaryContent(remote, target) {
		return false, nil
	}
	for _, receipt := range legacy {
		identity, err := domainexecution.IdentityFromContext(ctx)
		if err != nil {
			return false, err
		}
		receipt.TaskID, receipt.RunID, receipt.TraceID = string(identity.TaskID), string(identity.RunID), string(identity.TraceID)
		receipt.PreparedDiary.PublicationIntent = nil
		receipt.DiarySaved, receipt.Status, receipt.Reason = true, "complete", ""
		receipt.UpdatedAt = g.receiptNow().Format(time.RFC3339Nano)
		if err := g.receipts.Save(ctx, receipt); err != nil {
			return false, fmt.Errorf("recover owner-resolved diary receipt: %w", err)
		}
	}
	return true, nil
}

func (g *GmailIntake) newReceipt(ctx context.Context, message GmailMessage, status, reason string, prepared []appbacklog.IntakeRequest, ids []string) GmailReceipt {
	var actorID, taskID, runID, traceID string
	if scope, ok := domaintool.ToolExecutionScopeFromContext(ctx); ok {
		actorID = scope.ActorID
	}
	if identity, err := domainexecution.IdentityFromContext(ctx); err == nil {
		taskID = string(identity.TaskID)
		runID = string(identity.RunID)
		traceID = string(identity.TraceID)
	}
	return GmailReceipt{Schema: gmailSchema, Account: g.account, Message: cloneGmailMessage(message), Status: status, PolicyRevision: gmailPolicyRevision, Reason: sanitizeReason(reason, ""), Prepared: cloneIntakeRequests(prepared), BacklogItemIDs: appendUniqueStrings(nil, ids), ActorID: actorID, TaskID: taskID, RunID: runID, TraceID: traceID, OriginTaskID: taskID, OriginRunID: runID, OriginTraceID: traceID, UpdatedAt: g.receiptNow().Format(time.RFC3339Nano)}
}

func (g *GmailIntake) receiptNow() time.Time {
	if g != nil && g.clock != nil {
		return g.clock().UTC()
	}
	return time.Now().UTC()
}

func validateGmailPage(page GmailPage, account string) error {
	return validateGmailPageForQuery(page, account, GmailQuery)
}

func validateGmailPageForQuery(page GmailPage, account, query string) error {
	if page.Schema != gmailSchema {
		return errors.New("Gmail page schema is invalid")
	}
	if !utf8.ValidString(page.Account) || strings.TrimSpace(page.Account) == "" || strings.ContainsAny(page.Account, "\x00\r\n") || !strings.EqualFold(page.Account, account) {
		return errors.New("Gmail page account does not match the configured account")
	}
	if page.Query != query {
		return errors.New("Gmail page query does not match CORE policy")
	}
	if len(page.Messages) > maxGmailMessages {
		return errors.New("Gmail page message bound exceeded")
	}
	if !utf8.ValidString(page.NextPageToken) || len([]byte(page.NextPageToken)) > 4096 || strings.ContainsAny(page.NextPageToken, "\x00\r\n") {
		return errors.New("Gmail page cursor is invalid")
	}
	seen := make(map[string]struct{}, len(page.Messages))
	for _, message := range page.Messages {
		messageKey := strings.ToLower(message.ID)
		if _, exists := seen[messageKey]; exists {
			return errors.New("Gmail page contains duplicate message IDs")
		}
		seen[messageKey] = struct{}{}
		if err := validateGmailMessage(message); err != nil {
			return err
		}
	}
	return nil
}

func validateGmailMessage(message GmailMessage) error {
	if !isGmailHexID(message.ID) || !isGmailHexID(message.ThreadID) {
		return errors.New("Gmail message identity is invalid")
	}
	if !utf8.ValidString(message.Text) || strings.TrimSpace(message.Text) == "" || len([]byte(message.Text)) > maxGmailTextBytes {
		return errors.New("Gmail message text is invalid")
	}
	if !utf8.ValidString(message.Subject) || !utf8.ValidString(message.From) {
		return errors.New("Gmail message metadata is not valid UTF-8")
	}
	if _, err := time.Parse(time.RFC3339Nano, message.ReceivedAt); err != nil {
		return errors.New("Gmail message timestamp is invalid")
	}
	provided, err := normalizedSHA256(message.ContentHash)
	if err != nil {
		return errors.New("Gmail message content hash is invalid")
	}
	digest := sha256.Sum256([]byte(message.Text))
	if !strings.EqualFold(provided, hex.EncodeToString(digest[:])) {
		return errors.New("Gmail message content hash does not match text")
	}
	return nil
}

// ValidateGmailReceipt validates the semantic contents of one committed Gmail
// receipt. File stores call this owner function so persisted records cannot
// grow a second, independently maintained policy implementation.
func ValidateGmailReceipt(receipt GmailReceipt) error {
	if receipt.Schema != GmailEnvelopeSchema || strings.TrimSpace(receipt.Account) != receipt.Account || receipt.Account == "" || !utf8.ValidString(receipt.Account) || strings.ContainsAny(receipt.Account, "\x00\r\n") {
		return errors.New("receipt schema or account is invalid")
	}
	if err := validateGmailMessage(receipt.Message); err != nil {
		return err
	}
	if receipt.PolicyRevision != "" && (strings.TrimSpace(receipt.PolicyRevision) != receipt.PolicyRevision || !utf8.ValidString(receipt.PolicyRevision) || len([]byte(receipt.PolicyRevision)) > 128 || strings.ContainsAny(receipt.PolicyRevision, "\x00\r\n")) {
		return errors.New("receipt policy revision is invalid")
	}
	preparedCount := len(receipt.Prepared) + len(receipt.PreparedKnowledge)
	if receipt.PreparedDiary != nil {
		preparedCount++
	}
	switch receipt.Status {
	case "prepared":
		if preparedCount == 0 || len(receipt.Prepared) > maxGmailProposals || len(receipt.PreparedKnowledge) > maxGmailKnowledgeItems || preparedCount > maxGmailProposals+maxGmailKnowledgeItems {
			return errors.New("prepared receipt requests are invalid")
		}
	case "complete":
		if preparedCount == 0 || len(receipt.Prepared) > maxGmailProposals || len(receipt.PreparedKnowledge) > maxGmailKnowledgeItems || preparedCount > maxGmailProposals+maxGmailKnowledgeItems {
			return errors.New("complete receipt requests are invalid")
		}
	case "skipped", "blocked":
		if (receipt.Status == "skipped" && preparedCount != 0) || (receipt.Status == "blocked" && preparedCount != 0 && (receipt.PreparedDiary == nil || len(receipt.Prepared) != 0 || len(receipt.PreparedKnowledge) != 0)) || len(receipt.BacklogItemIDs) != 0 || len(receipt.KnowledgeItemIDs) != 0 {
			return errors.New("terminal receipt must not contain prepared requests or backlog item identities")
		}
	default:
		return errors.New("receipt status is invalid")
	}
	if (receipt.Status == "skipped" || receipt.Status == "blocked") && strings.TrimSpace(receipt.Reason) == "" {
		return errors.New("terminal Gmail receipt reason is required")
	}
	if !utf8.ValidString(receipt.Reason) || len([]byte(receipt.Reason)) > maxGmailReasonBytes || strings.ContainsAny(receipt.Reason, "\x00\r\n") {
		return errors.New("receipt reason is invalid")
	}
	if receipt.ActorID != "shiro" {
		return errors.New("receipt actor is invalid")
	}
	parsedTaskID, err := modulecore.ParseTaskID(receipt.TaskID)
	if err != nil || string(parsedTaskID) != receipt.TaskID {
		return errors.New("receipt task identity is invalid")
	}
	if err := modulecore.RunID(receipt.RunID).Validate(); err != nil {
		return errors.New("receipt run identity is invalid")
	}
	if receipt.TraceID != "" {
		if err := modulecore.TraceID(receipt.TraceID).Validate(); err != nil {
			return errors.New("receipt trace identity is invalid")
		}
	}
	parsedOriginTaskID, err := modulecore.ParseTaskID(receipt.OriginTaskID)
	if err != nil || string(parsedOriginTaskID) != receipt.OriginTaskID {
		return errors.New("receipt origin task identity is invalid")
	}
	if err := modulecore.RunID(receipt.OriginRunID).Validate(); err != nil {
		return errors.New("receipt origin run identity is invalid")
	}
	if receipt.OriginTraceID != "" {
		if err := modulecore.TraceID(receipt.OriginTraceID).Validate(); err != nil {
			return errors.New("receipt origin trace identity is invalid")
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, receipt.UpdatedAt); err != nil {
		return errors.New("receipt timestamp is invalid")
	}
	if len(receipt.BacklogItemIDs) > maxGmailProposals || len(receipt.KnowledgeItemIDs) > maxGmailKnowledgeItems {
		return errors.New("receipt backlog item identity bound exceeded")
	}
	if receipt.Status == "complete" && receipt.PreparedDiary == nil && len(receipt.BacklogItemIDs)+len(receipt.KnowledgeItemIDs) == 0 {
		return errors.New("complete receipt backlog item identities are invalid")
	}
	if receipt.Status == "complete" && len(receipt.BacklogItemIDs)+len(receipt.KnowledgeItemIDs) > preparedCount {
		return errors.New("complete receipt item identities are invalid")
	}
	if receipt.Status == "prepared" && len(receipt.BacklogItemIDs)+len(receipt.KnowledgeItemIDs) > preparedCount {
		return errors.New("prepared receipt backlog item identities are invalid")
	}
	seenIDs := make(map[string]struct{}, len(receipt.BacklogItemIDs))
	for _, id := range receipt.BacklogItemIDs {
		if strings.TrimSpace(id) != id {
			return errors.New("receipt backlog item identity is not canonical")
		}
		if _, exists := seenIDs[id]; exists {
			return errors.New("receipt backlog item identity is duplicated")
		}
		seenIDs[id] = struct{}{}
		if err := modulecore.BacklogItemID(id).Validate(); err != nil {
			return errors.New("receipt backlog item identity is invalid")
		}
	}
	for index, request := range receipt.Prepared {
		if err := validatePreparedGmailRequest(receipt, index, request); err != nil {
			return err
		}
	}
	seenKnowledgeIDs := make(map[string]struct{}, len(receipt.KnowledgeItemIDs))
	for _, id := range receipt.KnowledgeItemIDs {
		if strings.TrimSpace(id) != id || id == "" {
			return errors.New("receipt Knowledge item identity is not canonical")
		}
		if _, exists := seenKnowledgeIDs[id]; exists {
			return errors.New("receipt Knowledge item identity is duplicated")
		}
		seenKnowledgeIDs[id] = struct{}{}
	}
	for index, prepared := range receipt.PreparedKnowledge {
		if err := validatePreparedGmailKnowledge(receipt, index, prepared); err != nil {
			return err
		}
	}
	if receipt.PreparedDiary != nil {
		if len(receipt.Prepared) != 0 || len(receipt.PreparedKnowledge) != 0 || classifyGmailSubject(receipt.Message.Subject) != gmailSubjectDiary {
			return errors.New("diary receipt contains incompatible prepared outputs")
		}
		parsed, err := parseGmailDiary(receipt.Message)
		if err != nil {
			return fmt.Errorf("prepared diary source is invalid: %w", err)
		}
		archive := receipt.PreparedDiary.Archive
		diary := receipt.PreparedDiary.Diary
		receivedAt, receivedErr := time.Parse(time.RFC3339Nano, receipt.Message.ReceivedAt)
		if receivedErr != nil || receipt.Account != "nyukimin0811@gmail.com" || receipt.PreparedDiary.SourceKey != gmailLocator(receipt.Account, receipt.Message.ID) || archive.SourceRef != receipt.PreparedDiary.SourceKey || archive.OriginalText != receipt.Message.Text || archive.Title != receipt.Message.Subject || archive.SourceKind != "lumina_diary_email" || archive.AuthorID != "lumina" || archive.DiaryDate != parsed.Date || !archive.Protected || !archive.CreatedAt.Equal(receivedAt) {
			return errors.New("prepared diary archive does not match its original Gmail source")
		}
		if err := domainkm.ValidatePersonalArchiveEntry(archive); err != nil {
			return fmt.Errorf("prepared diary archive is invalid: %w", err)
		}
		if diary.ActorID != "lumina" || diary.Date != parsed.Date || diary.Revision != 1 || diary.Body != parsed.Body || diary.Reflection != parsed.Reflection {
			return errors.New("prepared BOARD diary does not match parsed Gmail source")
		}
		if receipt.PreparedDiary.PublicationIntent != nil {
			if err := validateDiaryPublicationIntent(receipt, *receipt.PreparedDiary.PublicationIntent); err != nil {
				return err
			}
		}
	}
	if (receipt.ArchiveSaved || receipt.DiarySaved) && receipt.PreparedDiary == nil {
		return errors.New("diary acknowledgments require a prepared diary")
	}
	if receipt.Status == "complete" && receipt.PreparedDiary != nil && (!receipt.ArchiveSaved || !receipt.DiarySaved) {
		return errors.New("complete diary receipt requires both sink acknowledgments")
	}
	if len(receipt.PreparedKnowledge) > 0 {
		preparedKnowledgeIDs := make(map[string]struct{}, len(receipt.PreparedKnowledge))
		for _, prepared := range receipt.PreparedKnowledge {
			preparedKnowledgeIDs[prepared.Item.ItemID] = struct{}{}
		}
		for _, id := range receipt.KnowledgeItemIDs {
			if _, exists := preparedKnowledgeIDs[id]; !exists {
				return errors.New("receipt Knowledge item identity does not match prepared evidence")
			}
		}
	}
	if len(receipt.TopicOutcomes) > maxGmailTopicOutcomes {
		return errors.New("receipt topic outcome bound exceeded")
	}
	if err := validateGmailTopicOutcomes(receipt.TopicOutcomes); err != nil {
		return err
	}
	return nil
}

func validateDiaryPublicationIntent(receipt GmailReceipt, intent GmailDiaryPublicationIntent) error {
	if len(intent.Sources) == 0 || len(intent.Sources) > 1024 {
		return errors.New("diary publication source bound exceeded")
	}
	if intent.Target.ActorID != "lumina" || intent.Target.Date != receipt.PreparedDiary.Diary.Date || intent.Target.Revision < 1 || !utf8.ValidString(intent.Target.Body) || !utf8.ValidString(intent.Target.Reflection) || len(intent.Target.Body)+len(intent.Target.Reflection) > maxGmailDiaryCombinedTextBytes {
		return errors.New("diary publication target is invalid")
	}
	if intent.Baseline == nil {
		if intent.Target.Revision != 1 {
			return errors.New("initial diary publication revision is invalid")
		}
	} else if intent.Baseline.ActorID != "lumina" || intent.Baseline.Date != intent.Target.Date || intent.Baseline.Revision < 1 || intent.Target.Revision != intent.Baseline.Revision+1 || len(intent.Baseline.Body)+len(intent.Baseline.Reflection) > maxGmailDiaryCombinedTextBytes {
		return errors.New("diary publication baseline is invalid")
	}
	seen := make(map[string]struct{}, len(intent.Sources))
	var previous time.Time
	previousID := ""
	containsReceipt := false
	encodedBound := len(intent.Target.Body) + len(intent.Target.Reflection)
	if intent.Baseline != nil {
		encodedBound += len(intent.Baseline.Body) + len(intent.Baseline.Reflection)
	}
	for index, source := range intent.Sources {
		if !isGmailHexID(source.MessageID) || source.MessageID == "" {
			return errors.New("diary publication source identity is invalid")
		}
		if _, err := normalizedSHA256(source.ContentHash); err != nil {
			return errors.New("diary publication source hash is invalid")
		}
		received, err := time.Parse(time.RFC3339Nano, source.ReceivedAt)
		if err != nil {
			return errors.New("diary publication source timestamp is invalid")
		}
		if index > 0 && (received.Before(previous) || (received.Equal(previous) && source.MessageID < previousID)) {
			return errors.New("diary publication sources are not canonically ordered")
		}
		previous, previousID = received, source.MessageID
		if _, exists := seen[source.MessageID]; exists {
			return errors.New("diary publication source is duplicated")
		}
		seen[source.MessageID] = struct{}{}
		encodedBound += len(source.MessageID) + len(source.ContentHash) + len(source.ReceivedAt) + 32
		if source.MessageID == receipt.Message.ID && strings.EqualFold(source.ContentHash, receipt.Message.ContentHash) && source.ReceivedAt == receipt.Message.ReceivedAt {
			containsReceipt = true
		}
	}
	if !containsReceipt {
		return errors.New("diary publication intent does not bind its receipt source")
	}
	if encodedBound > 512<<10 {
		return errors.New("diary publication intent byte bound exceeded")
	}
	return nil
}

func validatePreparedGmailRequest(receipt GmailReceipt, index int, request appbacklog.IntakeRequest) error {
	class := classifyGmailSubject(receipt.Message.Subject)
	if class == gmailSubjectSkipped || (class == gmailSubjectDirect && len(request.AcceptanceCriteria) != 0) || (class == gmailSubjectDaily && len(request.AcceptanceCriteria) == 0) {
		return errors.New("receipt prepared request does not match the current subject policy")
	}
	if request.BacklogItemID != "" || strings.TrimSpace(request.Title) == "" || strings.TrimSpace(request.Purpose) == "" || strings.TrimSpace(request.Body) == "" {
		return errors.New("receipt prepared request is incomplete")
	}
	if !utf8.ValidString(request.Title) || !utf8.ValidString(request.Purpose) || !utf8.ValidString(request.Body) || len([]byte(request.Body)) > maxGmailTextBytes {
		return errors.New("receipt prepared request text is invalid")
	}
	if class == gmailSubjectDirect && (request.Title != receipt.Message.Subject || request.Body != receipt.Message.Text) {
		return errors.New("direct Gmail request must preserve original message")
	}
	if request.Owner != "shiro" || request.OwnerModule != domainbacklog.LifecycleOwnerModule || request.Source != gmailLocator(receipt.Account, receipt.Message.ID) {
		return errors.New("receipt prepared request owner or source is invalid")
	}
	if err := appbacklog.ValidateSpecificationRefs(request.SpecificationRefs); err != nil {
		return err
	}
	if len(request.SourceRefs) == 0 {
		return errors.New("receipt prepared request source references are required")
	}
	if len(request.SourceRefs) > 16 {
		return errors.New("receipt prepared request source reference bound exceeded")
	}
	if len(request.AcceptanceCriteria) == 0 {
		if len(receipt.Prepared) != 1 || request.Purpose != gmailIntakePurpose {
			return errors.New("receipt prepared request acceptance criteria are invalid")
		}
	} else if !hasNonEmptyAcceptance(request.AcceptanceCriteria) {
		return errors.New("receipt prepared request acceptance criteria are invalid")
	}
	for _, criterion := range request.AcceptanceCriteria {
		if !utf8.ValidString(criterion) || len([]byte(criterion)) > maxGmailTextBytes {
			return errors.New("receipt acceptance criterion is invalid")
		}
	}
	expectedGmailLocator := gmailLocator(receipt.Account, receipt.Message.ID)
	messageHash, _ := normalizedSHA256(receipt.Message.ContentHash)
	gmailRefs, webRefs := 0, 0
	for _, ref := range request.SourceRefs {
		if err := validateGmailReceiptSourceRef(ref); err != nil {
			return err
		}
		switch ref.Type {
		case "gmail":
			gmailRefs++
			refHash, _ := normalizedSHA256(ref.ContentHash)
			if refHash != messageHash {
				return errors.New("receipt Gmail source hash does not match message")
			}
			wantLocator := expectedGmailLocator
			if len(request.AcceptanceCriteria) != 0 {
				wantLocator += "#topic=" + strconv.Itoa(index+1)
			}
			if ref.Locator != wantLocator || ref.CapturedAt != receipt.Message.ReceivedAt {
				return errors.New("receipt Gmail source locator is invalid")
			}
		case "web":
			webRefs++
		}
	}
	if gmailRefs != 1 {
		return errors.New("receipt must contain exactly one Gmail source reference")
	}
	if len(request.AcceptanceCriteria) == 0 && webRefs != 0 {
		return errors.New("direct Gmail request must not contain web source references")
	}
	if len(request.AcceptanceCriteria) != 0 && webRefs == 0 {
		return errors.New("verified Gmail request requires fetched web evidence")
	}
	return nil
}

func validateGmailReceiptSourceRef(ref domainbacklog.SourceRef) error {
	if strings.TrimSpace(ref.Locator) != ref.Locator || ref.Locator == "" || strings.ContainsAny(ref.Locator, "\x00\r\n") {
		return errors.New("receipt source reference locator is invalid")
	}
	if _, err := time.Parse(time.RFC3339Nano, ref.CapturedAt); err != nil {
		return errors.New("receipt source reference timestamp is invalid")
	}
	if !utf8.ValidString(ref.RawOrSummary) || len([]byte(ref.RawOrSummary)) > maxGmailSourceSummary || strings.ContainsRune(ref.RawOrSummary, '\x00') {
		return errors.New("receipt source reference summary is invalid")
	}
	if _, err := normalizedSHA256(ref.ContentHash); err != nil {
		return errors.New("receipt source reference hash is invalid")
	}
	switch ref.Type {
	case "gmail":
		if !strings.HasPrefix(ref.Locator, "gmail://") || ref.Strength != "" {
			return errors.New("Gmail source reference is invalid")
		}
	case "web":
		if ref.Strength != "primary" && ref.Strength != "secondary" {
			return errors.New("web source reference strength is invalid")
		}
		if _, err := modulewebgather.NormalizeURL(ref.Locator, false); err != nil {
			return errors.New("web source reference locator is invalid")
		}
	default:
		return errors.New("receipt source reference type is invalid")
	}
	return nil
}

func validateStoredReceipt(receipt GmailReceipt, account string, message GmailMessage) error {
	storedHash, storedHashErr := normalizedSHA256(receipt.Message.ContentHash)
	incomingHash, incomingHashErr := normalizedSHA256(message.ContentHash)
	if err := ValidateGmailReceipt(receipt); err != nil {
		return err
	}
	if !strings.EqualFold(receipt.Account, account) || receipt.Message.ID != message.ID || receipt.Message.ThreadID != message.ThreadID || storedHashErr != nil || incomingHashErr != nil || storedHash != incomingHash {
		return errors.New("Gmail receipt does not match the selected message")
	}
	return nil
}

func (g *GmailIntake) validateReceiptKnowledgeOwner(receipt GmailReceipt) error {
	if g == nil || strings.TrimSpace(g.userID) == "" {
		return errors.New("Gmail configured Knowledge owner is unavailable")
	}
	if receipt.PreparedDiary != nil && receipt.PreparedDiary.Archive.UserID != g.userID {
		return errors.New("prepared Gmail diary archive user does not match the configured owner")
	}
	for _, prepared := range receipt.PreparedKnowledge {
		if prepared.Item.UserID != g.userID {
			return errors.New("prepared Gmail Knowledge item user does not match the configured owner")
		}
	}
	return nil
}

func (g *GmailIntake) validateDiarySourceScope(receipt GmailReceipt) error {
	if g == nil || receipt.Account != g.account || receipt.ActorID != "shiro" || receipt.PreparedDiary == nil {
		return errors.New("diary source receipt scope does not match the configured account and actor")
	}
	if err := ValidateGmailReceipt(receipt); err != nil {
		return fmt.Errorf("diary source receipt is invalid: %w", err)
	}
	if err := g.validateReceiptKnowledgeOwner(receipt); err != nil {
		return err
	}
	return nil
}

type gmailSubjectClass string

const (
	gmailSubjectDaily   gmailSubjectClass = "daily"
	gmailSubjectDirect  gmailSubjectClass = "direct"
	gmailSubjectSkipped gmailSubjectClass = "skipped"
	gmailSubjectDiary   gmailSubjectClass = "diary"
)

func classifyGmailSubject(subject string) gmailSubjectClass {
	if gmailDiarySubjectPattern.MatchString(strings.TrimSpace(subject)) {
		return gmailSubjectDiary
	}
	lower := strings.ToLower(subject)
	if strings.Contains(lower, "rencrow") && strings.Contains(lower, "backlog") {
		return gmailSubjectDirect
	}
	if strings.Contains(lower, strings.ToLower(gmailDailySubject)) {
		return gmailSubjectDaily
	}
	return gmailSubjectSkipped
}

func directGmailRequest(account string, message GmailMessage) appbacklog.IntakeRequest {
	locator := gmailLocator(account, message.ID)
	return appbacklog.IntakeRequest{Kind: "idea", Title: message.Subject, Body: message.Text, Purpose: gmailIntakePurpose, Source: locator, SourceRefs: []domainbacklog.SourceRef{gmailSourceRef(message, locator)}, Owner: "shiro", OwnerModule: domainbacklog.LifecycleOwnerModule}
}

func gmailSourceRef(message GmailMessage, locator string) domainbacklog.SourceRef {
	hash, _ := normalizedSHA256(message.ContentHash)
	return domainbacklog.SourceRef{Type: "gmail", Locator: locator, ContentHash: hash, CapturedAt: message.ReceivedAt, RawOrSummary: "Gmail message source"}
}

func gmailLocator(account, id string) string {
	accountSegment := strings.ReplaceAll(url.QueryEscape(strings.TrimSpace(account)), "+", "%20")
	return "gmail://" + accountSegment + "/messages/" + url.PathEscape(strings.TrimSpace(id))
}

func normalizedSHA256(value string) (string, error) {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(value), "sha256:") {
		value = strings.TrimSpace(value[len("sha256:"):])
	}
	if len(value) != sha256.Size*2 {
		return "", errors.New("sha256 must be 64 hexadecimal characters")
	}
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != sha256.Size {
		return "", errors.New("sha256 is not hexadecimal")
	}
	return strings.ToLower(value), nil
}

func isGmailHexID(value string) bool {
	if value == "" || len(value) > 128 {
		return false
	}
	for _, char := range value {
		if !((char >= '0' && char <= '9') || (char >= 'a' && char <= 'f') || (char >= 'A' && char <= 'F')) {
			return false
		}
	}
	return true
}

// appendUniqueStrings is a local deterministic collection helper for Gmail
// report and receipt IDs. Backlog lifecycle helpers remain package-private.
func appendUniqueStrings(existing, incoming []string) []string {
	out := append([]string(nil), existing...)
	seen := make(map[string]struct{}, len(out)+len(incoming))
	for _, value := range out {
		seen[value] = struct{}{}
	}
	for _, value := range incoming {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	return out
}

func hasNonEmptyAcceptance(values []string) bool {
	if len(values) == 0 {
		return false
	}
	for _, value := range values {
		if strings.TrimSpace(value) == "" {
			return false
		}
	}
	return true
}

func cleanAcceptance(values []string) []string {
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		cleaned = append(cleaned, strings.TrimSpace(value))
	}
	return cleaned
}

func sanitizeReason(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	if !utf8.ValidString(value) {
		return fallback
	}
	value = strings.Join(strings.Fields(value), " ")
	if len([]byte(value)) > maxGmailReasonBytes {
		value = truncateUTF8(value, maxGmailReasonBytes)
	}
	return value
}

func sanitizeSourceSummary(value string) string {
	value = strings.TrimSpace(value)
	if !utf8.ValidString(value) || strings.ContainsAny(value, "\x00\r\n") {
		return ""
	}
	return truncateUTF8(value, maxGmailSourceSummary)
}

func truncateUTF8(value string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	raw := []byte(value)
	if len(raw) <= maxBytes {
		return value
	}
	raw = raw[:maxBytes]
	for len(raw) > 0 && !utf8.Valid(raw) {
		raw = raw[:len(raw)-1]
	}
	return string(raw)
}

func cloneGmailMessage(message GmailMessage) GmailMessage { return message }

func cloneGmailReceipt(receipt GmailReceipt) GmailReceipt {
	if receipt.PreparedDiary != nil {
		prepared := *receipt.PreparedDiary
		if prepared.PublicationIntent != nil {
			intent := *prepared.PublicationIntent
			if intent.Baseline != nil {
				baseline := *intent.Baseline
				intent.Baseline = &baseline
			}
			intent.Sources = append([]GmailDiaryPublicationSource(nil), intent.Sources...)
			prepared.PublicationIntent = &intent
		}
		receipt.PreparedDiary = &prepared
	}
	receipt.Prepared = cloneIntakeRequests(receipt.Prepared)
	receipt.PreparedKnowledge = cloneGmailPreparedKnowledge(receipt.PreparedKnowledge)
	receipt.TopicOutcomes = cloneGmailTopicOutcomes(receipt.TopicOutcomes)
	receipt.BacklogItemIDs = append([]string(nil), receipt.BacklogItemIDs...)
	receipt.KnowledgeItemIDs = append([]string(nil), receipt.KnowledgeItemIDs...)
	return receipt
}

func cloneIntakeRequest(request appbacklog.IntakeRequest) appbacklog.IntakeRequest {
	request.ExpectedEffect = append([]string(nil), request.ExpectedEffect...)
	request.RelationRefs = append([]string(nil), request.RelationRefs...)
	request.TargetModules = append([]string(nil), request.TargetModules...)
	request.ConsumerModules = append([]string(nil), request.ConsumerModules...)
	request.AffectedModules = append([]string(nil), request.AffectedModules...)
	request.AcceptanceCriteria = append([]string(nil), request.AcceptanceCriteria...)
	request.SourceRefs = append([]domainbacklog.SourceRef(nil), request.SourceRefs...)
	request.SpecificationRefs = append([]string(nil), request.SpecificationRefs...)
	request.Tags = append([]string(nil), request.Tags...)
	request.DependsOn = append([]string(nil), request.DependsOn...)
	request.RelatedIDs = append([]string(nil), request.RelatedIDs...)
	return request
}

func cloneIntakeRequests(requests []appbacklog.IntakeRequest) []appbacklog.IntakeRequest {
	if len(requests) == 0 {
		return nil
	}
	cloned := make([]appbacklog.IntakeRequest, 0, len(requests))
	for _, request := range requests {
		cloned = append(cloned, cloneIntakeRequest(request))
	}
	return cloned
}
