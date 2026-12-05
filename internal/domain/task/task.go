package task

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/conversation"
	domainsession "github.com/Nyukimin/RenCrow_CORE/internal/domain/session"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

var ErrNotFound = errors.New("task not found")

type Status string

const (
	StatusQueued     Status = "queued"
	StatusRunning    Status = "running"
	StatusWaiting    Status = "waiting"
	StatusBlocked    Status = "blocked"
	StatusFailed     Status = "failed"
	StatusSucceeded  Status = "succeeded"
	StatusCancelled  Status = "cancelled"
	StatusSuperseded Status = "superseded"
)

type Priority string

const (
	PriorityLow      Priority = "low"
	PriorityNormal   Priority = "normal"
	PriorityHigh     Priority = "high"
	PriorityCritical Priority = "critical"
)

type InterruptPolicy string

const (
	InterruptNotifyDoneOrBlocked InterruptPolicy = "notify_on_done_or_blocked"
	InterruptSilent              InterruptPolicy = "silent"
)

type NotificationLevel string

const (
	NotificationDone     NotificationLevel = "done"
	NotificationFailed   NotificationLevel = "failed"
	NotificationBlocked  NotificationLevel = "blocked"
	NotificationCritical NotificationLevel = "critical"
	NotificationProgress NotificationLevel = "progress"
)

type Route string

const (
	RouteCode       Route = "CODE"
	RouteResearch   Route = "RESEARCH"
	RouteOperations Route = "OPS"
	RouteGeneral    Route = "GENERAL"
	RouteCHAT       Route = "CHAT"
	RoutePLAN       Route = "PLAN"
	RouteANALYZE    Route = "ANALYZE"
	RouteWILD       Route = "WILD"
	RouteCODE1      Route = "CODE1"
	RouteCODE2      Route = "CODE2"
	RouteCODE3      Route = "CODE3"
	RouteCODE4      Route = "CODE4"
	RouteGAME       Route = "GAME"
)

type ProductionStage string

const ProductionStageConstraintKey = "rencrow_production_stage_v1"
const ProductionTextRunesConstraintKey = "rencrow_production_text_runes_v2"
const CreativeTaskV02SchemaVersion = "creative-task.v0.2"

const MaxProductionTextRunes = 16000

const (
	ProductionStageIdeate ProductionStage = "ideate"
	ProductionStageAuthor ProductionStage = "author"
	ProductionStageVerify ProductionStage = "verify"
)

type ProductionActivity string

const (
	ProductionActivityCreativeIdeation ProductionActivity = "creative_ideation"
	ProductionActivityTextDraft        ProductionActivity = "text_draft"
	ProductionActivityCreativeReview   ProductionActivity = "creative_review"
)

// TextRuneRange bounds the number of Unicode code points in a generated text
// body after leading and trailing whitespace are excluded.
type TextRuneRange struct {
	Min int `json:"min"`
	Max int `json:"max"`
}

func (r TextRuneRange) Validate() error {
	if r.Min < 1 || r.Max < r.Min || r.Max > MaxProductionTextRunes {
		return errors.New("text rune range is outside the supported bounds")
	}
	return nil
}

// ParseTextRuneRange accepts only the canonical decimal MIN..MAX form. An
// exact count is represented by repeating the same endpoint on both sides.
func ParseTextRuneRange(value string) (TextRuneRange, error) {
	if strings.TrimSpace(value) != value {
		return TextRuneRange{}, errors.New("text rune range is not canonical")
	}
	parts := strings.Split(value, "..")
	if len(parts) != 2 {
		return TextRuneRange{}, errors.New("text rune range is not canonical")
	}
	minimum, minErr := strconv.Atoi(parts[0])
	maximum, maxErr := strconv.Atoi(parts[1])
	if minErr != nil || maxErr != nil || strconv.Itoa(minimum) != parts[0] || strconv.Itoa(maximum) != parts[1] {
		return TextRuneRange{}, errors.New("text rune range is not canonical")
	}
	rangeValue := TextRuneRange{Min: minimum, Max: maximum}
	if err := rangeValue.Validate(); err != nil {
		return TextRuneRange{}, err
	}
	return rangeValue, nil
}

// Production associates a read-only Task with its text-production stage.
// It carries no execution capability; the accepted delegation remains the
// trusted source for the stage and activity values.
type Production struct {
	Stage         ProductionStage    `json:"stage"`
	Activity      ProductionActivity `json:"activity"`
	SchemaVersion string             `json:"schema_version,omitempty"`
	TextRunes     *TextRuneRange     `json:"text_runes,omitempty"`
}

func NewProduction(stage ProductionStage) (Production, error) {
	production := Production{Stage: stage}
	switch stage {
	case ProductionStageIdeate:
		production.Activity = ProductionActivityCreativeIdeation
	case ProductionStageAuthor:
		production.Activity = ProductionActivityTextDraft
	case ProductionStageVerify:
		production.Activity = ProductionActivityCreativeReview
	default:
		return Production{}, errors.New("invalid production stage")
	}
	return production, nil
}

func NewProductionWithTextRunes(stage ProductionStage, textRunes TextRuneRange) (Production, error) {
	if stage != ProductionStageAuthor {
		return Production{}, errors.New("text rune conditions require the author production stage")
	}
	production, err := NewProduction(stage)
	if err != nil {
		return Production{}, err
	}
	production.SchemaVersion = CreativeTaskV02SchemaVersion
	production.TextRunes = &textRunes
	if err := production.Validate(); err != nil {
		return Production{}, err
	}
	return production, nil
}

// ProductionFromAgentConstraints converts only the reserved production
// constraints. Other handoff constraints remain part of the delegation but
// do not alter Task metadata.
func ProductionFromAgentConstraints(constraints []conversation.AgentConstraint, actorID string) (*Production, error) {
	var stage ProductionStage
	var textRunesText string
	stageFound, textRunesFound := false, false
	for _, constraint := range constraints {
		switch constraint.Key {
		case ProductionStageConstraintKey:
			if stageFound {
				return nil, errors.New("production stage metadata is duplicated")
			}
			stageFound = true
			stage = ProductionStage(constraint.Text)
		case ProductionTextRunesConstraintKey:
			if textRunesFound {
				return nil, errors.New("text rune condition is duplicated")
			}
			textRunesFound = true
			textRunesText = constraint.Text
		}
	}
	if !stageFound && !textRunesFound {
		return nil, nil
	}
	if actorID != "midori" {
		return nil, errors.New("production metadata is only supported for Midori")
	}
	if !stageFound {
		return nil, errors.New("text rune condition requires production stage metadata")
	}
	production, err := NewProduction(stage)
	if err != nil {
		return nil, errors.New("invalid production stage")
	}
	if !textRunesFound {
		return &production, nil
	}
	if stage != ProductionStageAuthor {
		return nil, errors.New("text rune condition requires the author production stage")
	}
	textRunes, err := ParseTextRuneRange(textRunesText)
	if err != nil {
		return nil, errors.New("text rune condition is invalid")
	}
	production, err = NewProductionWithTextRunes(stage, textRunes)
	if err != nil {
		return nil, errors.New("versioned text production metadata is invalid")
	}
	return &production, nil
}

func (p Production) Validate() error {
	expected, err := NewProduction(p.Stage)
	if err != nil {
		return err
	}
	if p.Activity != expected.Activity {
		return errors.New("production activity does not match stage")
	}
	switch p.SchemaVersion {
	case "":
		if p.TextRunes != nil {
			return errors.New("versionless production cannot contain text rune conditions")
		}
	case CreativeTaskV02SchemaVersion:
		if p.Stage != ProductionStageAuthor || p.TextRunes == nil {
			return errors.New("creative-task.v0.2 requires author stage text rune conditions")
		}
		if err := p.TextRunes.Validate(); err != nil {
			return fmt.Errorf("text rune range is invalid: %w", err)
		}
	default:
		return errors.New("production schema version is unsupported")
	}
	return nil
}

// OriginPublicationProvenance freezes the canonical Session publication
// identity that authorized a root Task's public origin. Task.OwnerID remains
// the CORE Agent owner and is intentionally not used as User ownership.
// Legacy Tasks may omit this value; they remain executable but are not public.
type OriginPublicationProvenance struct {
	PublicationIncarnation string                       `json:"publication_incarnation"`
	Channel                string                       `json:"channel"`
	ChannelAddress         string                       `json:"channel_address"`
	Audience               conversation.SessionAudience `json:"audience"`
	OwnerID                string                       `json:"owner_id,omitempty"`
}

// AutonomousTask marks a bounded, actor-owned private task created by the
// autonomous task-intake loop. Its source chain is metadata rather than Task
// hierarchy: these Tasks remain unparented and cannot inherit capabilities.
type AutonomousTask struct {
	PolicyVersion      string             `json:"policy_version"`
	Kind               AutonomousTaskKind `json:"kind"`
	Date               string             `json:"date"`
	RootTaskID         modulecore.TaskID  `json:"root_task_id"`
	SourceTaskID       modulecore.TaskID  `json:"source_task_id,omitempty"`
	SourceRunID        modulecore.RunID   `json:"source_run_id,omitempty"`
	SourceOutputSHA256 string             `json:"source_output_sha256,omitempty"`
	Depth              int                `json:"depth"`
}

type AutonomousTaskKind string

const (
	AutonomousTaskKindPlan      AutonomousTaskKind = "plan"
	AutonomousTaskKindWork      AutonomousTaskKind = "work"
	AutonomousPolicyVersion                        = "autonomous-task.v1"
	AutonomousMaxDepth                             = 3
	AutonomousPlanInputMaxBytes                    = 128 << 10
	AutonomousWorkInputMaxBytes                    = 4096
)

// AutonomousDecision is the immutable result of evaluating an autonomous
// plan. A continue decision names the deterministic work Task it authorizes.
type AutonomousDecision struct {
	Decision        AutonomousDecisionKind `json:"decision"`
	Reason          string                 `json:"reason"`
	Title           string                 `json:"title,omitempty"`
	Objective       string                 `json:"objective,omitempty"`
	Completion      string                 `json:"completion,omitempty"`
	CandidateTaskID modulecore.TaskID      `json:"candidate_task_id,omitempty"`
}

const (
	AutonomousDecisionStop     AutonomousDecisionKind = "stop"
	AutonomousDecisionContinue AutonomousDecisionKind = "continue"
)

type AutonomousDecisionKind string

// NewOriginPublicationProvenance copies only a verified immutable turn
// binding. The Task owner separately checks that this proof came from the
// current request context before the Task's first save.
func NewOriginPublicationProvenance(binding conversation.SessionBinding) (OriginPublicationProvenance, error) {
	if err := binding.ValidateForPublication(); err != nil {
		return OriginPublicationProvenance{}, fmt.Errorf("SessionBinding is not publishable: %w", err)
	}
	address := binding.ChannelAddress()
	provenance := OriginPublicationProvenance{
		PublicationIncarnation: binding.PublicationIncarnation(),
		Channel:                address.ChannelType(),
		ChannelAddress:         address.ExternalConversationID(),
		Audience:               binding.Audience(),
		OwnerID:                binding.OwnerID(),
	}
	if err := provenance.Validate(binding.SessionID()); err != nil {
		return OriginPublicationProvenance{}, err
	}
	return provenance, nil
}

// Validate checks the durable publication proof against the Task's canonical
// origin Session ID. It does not infer missing provenance for legacy records.
func (p OriginPublicationProvenance) Validate(sessionID modulecore.SessionID) error {
	if err := sessionID.Validate(); err != nil {
		return fmt.Errorf("origin publication session_id is invalid: %w", err)
	}
	if err := domainsession.ValidatePublicationIncarnation(p.PublicationIncarnation); err != nil {
		return fmt.Errorf("origin publication incarnation is invalid: %w", err)
	}
	address, err := conversation.NewChannelAddress(p.Channel, p.ChannelAddress)
	if err != nil {
		return fmt.Errorf("origin publication ChannelAddress is invalid: %w", err)
	}
	if address.ChannelType() != p.Channel || address.ExternalConversationID() != p.ChannelAddress {
		return fmt.Errorf("origin publication ChannelAddress must be normalized")
	}
	switch p.Audience {
	case conversation.SessionAudiencePublic:
		if p.OwnerID != "" {
			return fmt.Errorf("public origin publication must not include a User owner")
		}
	case conversation.SessionAudiencePrivate:
		if err := domainsession.ValidateOwnerID(p.OwnerID); err != nil {
			return fmt.Errorf("private origin publication owner is invalid: %w", err)
		}
	default:
		return fmt.Errorf("origin publication audience is invalid: %q", p.Audience)
	}
	return nil
}

// Task is the durable executable work aggregate. The canonical TaskID and
// origin identities are kept separate from runtime trace, run, and transport
// identities owned by their respective boundaries.
type Task struct {
	TaskID                   modulecore.TaskID                     `json:"task_id"`
	Title                    string                                `json:"title"`
	ModuleID                 string                                `json:"module_id,omitempty"`
	ModuleRoot               string                                `json:"module_root,omitempty"`
	Route                    Route                                 `json:"route"`
	RoutingEventID           modulecore.EventID                    `json:"routing_event_id,omitempty"`
	OwnerID                  string                                `json:"owner_id,omitempty"`
	Assignee                 string                                `json:"assignee,omitempty"`
	AssignmentEventID        modulecore.EventID                    `json:"assignment_event_id,omitempty"`
	CoderRoles               []string                              `json:"coder_roles,omitempty"`
	Status                   Status                                `json:"status"`
	Priority                 Priority                              `json:"priority"`
	ParentTaskID             modulecore.TaskID                     `json:"parent_task_id,omitempty"`
	DependencyTaskIDs        []modulecore.TaskID                   `json:"dependency_task_ids,omitempty"`
	OriginSessionID          modulecore.SessionID                  `json:"origin_session_id,omitempty"`
	OriginThreadID           modulecore.ThreadID                   `json:"origin_thread_id,omitempty"`
	OriginTurnID             modulecore.TurnID                     `json:"origin_turn_id,omitempty"`
	OriginMessageID          modulecore.MessageID                  `json:"origin_message_id,omitempty"`
	OriginPublication        *OriginPublicationProvenance          `json:"origin_publication,omitempty"`
	AcceptedOPSClaim         *AcceptedOPSClaim                     `json:"accepted_ops_claim,omitempty"`
	ExpectedCriteriaRevision string                                `json:"expected_criteria_revision,omitempty"`
	NativeResumeClaims       []NativeOPSResumeClaim                `json:"native_resume_claims,omitempty"`
	WorkstreamID             modulecore.WorkstreamID               `json:"workstream_id,omitempty"`
	GoalID                   modulecore.GoalID                     `json:"goal_id,omitempty"`
	Production               *Production                           `json:"production,omitempty"`
	Autonomous               *AutonomousTask                       `json:"autonomous,omitempty"`
	PrivateAccess            *TaskPrivateAccess                    `json:"private_access,omitempty"`
	Timing                   *modulecore.TaskTiming                `json:"timing,omitempty"`
	Activity                 *ActivityMetadata                     `json:"activity,omitempty"`
	TaskCenterExecution      *TaskCenterExecution                  `json:"task_center_execution,omitempty"`
	NativePlanningInvocation *NativePlanningInvocation             `json:"native_planning_invocation,omitempty"`
	TaskMeetingInvocation    *TaskMeetingInvocation                `json:"task_meeting_invocation,omitempty"`
	TaskMeetingResult        *TaskMeetingGenerationResultReference `json:"task_meeting_result,omitempty"`
	SupersedesTaskID         modulecore.TaskID                     `json:"supersedes_task_id,omitempty"`
	InterruptPolicy          InterruptPolicy                       `json:"interrupt_policy"`
	ReadOnly                 bool                                  `json:"read_only"`
	CreatedAt                time.Time                             `json:"created_at"`
	UpdatedAt                time.Time                             `json:"updated_at"`
	StartedAt                *time.Time                            `json:"started_at,omitempty"`
	FinishedAt               *time.Time                            `json:"finished_at,omitempty"`
	Summary                  string                                `json:"summary,omitempty"`
	WaitingReason            string                                `json:"waiting_reason,omitempty"`
	NextActions              []string                              `json:"next_actions,omitempty"`
	Evidence                 []string                              `json:"evidence,omitempty"`
	Artifacts                []string                              `json:"artifacts,omitempty"`
	ResearchBinding          *ResearchExecutionBinding             `json:"research_binding,omitempty"`
	ResearchResult           *ResearchResultProjection             `json:"research_result,omitempty"`
	ReadingEdition           string                                `json:"reading_edition,omitempty"`
	ReadingUnit              string                                `json:"reading_unit,omitempty"`
}

type SharedRoleContext struct {
	TaskID                      modulecore.TaskID            `json:"task_id"`
	PrivateText                 *PrivateTextCheckpoint       `json:"private_text,omitempty"`
	AutonomousDecision          *AutonomousDecision          `json:"autonomous_decision,omitempty"`
	GameSpec                    *GameSpec                    `json:"game_spec,omitempty"`
	GameProgress                *GameProgress                `json:"game_progress,omitempty"`
	UserIntent                  string                       `json:"user_intent,omitempty"`
	ModuleID                    string                       `json:"module_id,omitempty"`
	ModuleRoot                  string                       `json:"module_root,omitempty"`
	RelevantFiles               []string                     `json:"relevant_files,omitempty"`
	Decisions                   []string                     `json:"decisions,omitempty"`
	Constraints                 []string                     `json:"constraints,omitempty"`
	CurrentPlan                 string                       `json:"current_plan,omitempty"`
	LatestStatus                string                       `json:"latest_status,omitempty"`
	Artifacts                   []string                     `json:"artifacts,omitempty"`
	HandoffNotes                string                       `json:"handoff_notes,omitempty"`
	TaskMeetingConsumedMessages []TaskMeetingConsumedMessage `json:"task_meeting_consumed_messages,omitempty"`
	UpdatedAt                   time.Time                    `json:"updated_at"`
}

type Notification struct {
	Type        string            `json:"type"`
	Level       NotificationLevel `json:"level"`
	TaskID      modulecore.TaskID `json:"task_id"`
	Title       string            `json:"title"`
	Assignee    string            `json:"assignee,omitempty"`
	Route       Route             `json:"route,omitempty"`
	ModuleID    string            `json:"module_id,omitempty"`
	Status      Status            `json:"status"`
	Summary     string            `json:"summary,omitempty"`
	NextActions []string          `json:"next_actions,omitempty"`
	Interrupt   bool              `json:"interrupt"`
	CreatedAt   time.Time         `json:"created_at"`
}

const MaxTaskListPageSize = 256

type Filter struct {
	Status   Status
	ModuleID string
	Assignee string
	Route    Route
	Limit    int
	// TaskIDAfter opts into stable ascending TaskID pagination. A non-nil
	// pointer enables keyset paging; its zero value requests the first page.
	// Use it with a Limit in [1, MaxTaskListPageSize]. Normal List order is
	// unchanged when this cursor is nil.
	TaskIDAfter *modulecore.TaskID
}

func (t *Task) ApplyDefaults(now time.Time) {
	if t.TaskID == "" {
		t.TaskID = modulecore.NewTaskID()
	}
	if t.Status == "" {
		t.Status = StatusQueued
	}
	if t.Priority == "" {
		t.Priority = PriorityNormal
	}
	if t.Route == "" {
		t.Route = RouteGeneral
	}
	if t.InterruptPolicy == "" {
		t.InterruptPolicy = InterruptNotifyDoneOrBlocked
	}
	if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
}

func (t Task) Validate() error {
	if t.ModuleID == BookshelfReadingModule || t.ReadingEdition != "" || t.ReadingUnit != "" {
		if !t.IsBookshelfReading() || t.Route != RouteGeneral || !t.ReadOnly || t.Assignee == "" {
			return errors.New("bookshelf task requires an edition, unit and named read-only reader")
		}
	}
	if err := t.TaskID.Validate(); err != nil {
		return fmt.Errorf("task_id is invalid: %w", err)
	}
	if strings.TrimSpace(t.Title) == "" {
		return fmt.Errorf("title is required")
	}
	if !ValidStatus(t.Status) {
		return fmt.Errorf("invalid status: %s", t.Status)
	}
	if !ValidPriority(t.Priority) {
		return fmt.Errorf("invalid priority: %s", t.Priority)
	}
	if !ValidRoute(t.Route) {
		return fmt.Errorf("invalid route: %s", t.Route)
	}
	if !ValidInterruptPolicy(t.InterruptPolicy) {
		return fmt.Errorf("invalid interrupt_policy: %s", t.InterruptPolicy)
	}
	if t.CreatedAt.IsZero() || t.UpdatedAt.IsZero() {
		return fmt.Errorf("created_at and updated_at are required")
	}
	if t.UpdatedAt.Before(t.CreatedAt) {
		return fmt.Errorf("updated_at must not precede created_at")
	}
	if t.Status == StatusWaiting && strings.TrimSpace(t.WaitingReason) == "" {
		return fmt.Errorf("waiting_reason is required while waiting")
	}
	if err := validateOptionalID(t.ParentTaskID); err != nil {
		return fmt.Errorf("parent_task_id is invalid: %w", err)
	}
	if t.ParentTaskID == t.TaskID {
		return fmt.Errorf("task cannot parent itself")
	}
	seenDependencies := make(map[modulecore.TaskID]struct{}, len(t.DependencyTaskIDs))
	for _, dependency := range t.DependencyTaskIDs {
		if err := dependency.Validate(); err != nil {
			return fmt.Errorf("dependency_task_id is invalid: %w", err)
		}
		if dependency == t.TaskID {
			return fmt.Errorf("task cannot depend on itself")
		}
		if _, exists := seenDependencies[dependency]; exists {
			return fmt.Errorf("duplicate dependency_task_id")
		}
		seenDependencies[dependency] = struct{}{}
	}
	if err := validateOptionalID(t.OriginSessionID); err != nil {
		return fmt.Errorf("origin_session_id is invalid: %w", err)
	}
	if err := validateOptionalID(t.OriginThreadID); err != nil {
		return fmt.Errorf("origin_thread_id is invalid: %w", err)
	}
	if err := validateOptionalID(t.OriginTurnID); err != nil {
		return fmt.Errorf("origin_turn_id is invalid: %w", err)
	}
	if err := validateOptionalID(t.OriginMessageID); err != nil {
		return fmt.Errorf("origin_message_id is invalid: %w", err)
	}
	if t.OriginPublication != nil {
		if err := t.OriginPublication.Validate(t.OriginSessionID); err != nil {
			return fmt.Errorf("origin_publication is invalid: %w", err)
		}
	}
	if t.AcceptedOPSClaim != nil {
		if err := t.AcceptedOPSClaim.Validate(t); err != nil {
			return fmt.Errorf("accepted_ops_claim is invalid: %w", err)
		}
	}
	if t.Production != nil {
		if err := t.Production.Validate(); err != nil {
			return fmt.Errorf("production is invalid: %w", err)
		}
	}
	if t.Autonomous != nil {
		if err := t.Autonomous.Validate(t); err != nil {
			return fmt.Errorf("autonomous metadata is invalid: %w", err)
		}
	}
	if t.ExpectedCriteriaRevision != "" && !ValidCriteriaRevision(t.ExpectedCriteriaRevision) {
		return fmt.Errorf("expected_criteria_revision must be a lowercase SHA-256 revision")
	}
	if err := t.ValidateNativeOPSResumeClaims(); err != nil {
		return fmt.Errorf("native_resume_claims are invalid: %w", err)
	}
	if err := validateOptionalID(t.WorkstreamID); err != nil {
		return fmt.Errorf("workstream_id is invalid: %w", err)
	}
	if err := validateOptionalID(t.GoalID); err != nil {
		return fmt.Errorf("goal_id is invalid: %w", err)
	}
	if t.PrivateAccess != nil {
		if err := t.PrivateAccess.Validate(); err != nil {
			return fmt.Errorf("private_access is invalid: %w", err)
		}
		if t.WorkstreamID == "" || t.GoalID == "" {
			return fmt.Errorf("private_access requires workstream_id and goal_id: %w", ErrPrivateTaskAccessInvalid)
		}
	}
	if t.Timing != nil {
		if err := t.Timing.Validate(); err != nil {
			return fmt.Errorf("timing is invalid: %w", err)
		}
	}
	if t.Activity != nil {
		if err := t.Activity.Validate(t.Status); err != nil {
			return fmt.Errorf("activity metadata is invalid: %w", err)
		}
	}
	if t.TaskCenterExecution != nil {
		if err := t.TaskCenterExecution.Validate(t); err != nil {
			return fmt.Errorf("task_center_execution is invalid: %w", err)
		}
	}
	if t.TaskMeetingInvocation != nil {
		if err := t.TaskMeetingInvocation.Validate(t); err != nil {
			return fmt.Errorf("task_meeting_invocation is invalid: %w", err)
		}
	}
	if t.TaskMeetingResult != nil {
		if t.TaskMeetingInvocation == nil || t.TaskMeetingResult.ValidateTask(t) != nil ||
			(t.TaskMeetingInvocation.Purpose != TaskMeetingPurposeReport && t.TaskMeetingInvocation.Purpose != TaskMeetingPurposeAnswer) ||
			t.Status != StatusSucceeded {
			return errors.New("task_meeting_result is not bound to the succeeded generation invocation")
		}
	} else if t.TaskMeetingInvocation != nil && (t.TaskMeetingInvocation.Purpose == TaskMeetingPurposeReport || t.TaskMeetingInvocation.Purpose == TaskMeetingPurposeAnswer) && t.Status == StatusSucceeded {
		return errors.New("succeeded TaskMeeting generation requires its canonical message reference")
	}
	if t.ResearchResult != nil {
		if err := t.ResearchResult.Validate(t); err != nil {
			return fmt.Errorf("research_result is invalid: %w", err)
		}
	}
	if t.ResearchBinding != nil {
		if err := t.ResearchBinding.Validate(t); err != nil {
			return fmt.Errorf("research_binding is invalid: %w", err)
		}
		if t.Autonomous != nil || t.TaskCenterExecution != nil || t.NativePlanningInvocation != nil || t.TaskMeetingInvocation != nil {
			return errors.New("Research execution binding cannot be combined with another typed Task owner")
		}
	}
	managed := 0
	for _, present := range []bool{t.TaskCenterExecution != nil, t.NativePlanningInvocation != nil, t.TaskMeetingInvocation != nil} {
		if present {
			managed++
		}
	}
	if managed > 1 {
		return errors.New("Task may have only one native owner-managed provenance")
	}
	if t.NativePlanningInvocation != nil {
		if err := t.NativePlanningInvocation.Validate(t); err != nil {
			return fmt.Errorf("native_planning_invocation is invalid: %w", err)
		}
	}
	if err := validateOptionalID(t.RoutingEventID); err != nil {
		return fmt.Errorf("routing_event_id is invalid: %w", err)
	}
	if err := validateOptionalID(t.AssignmentEventID); err != nil {
		return fmt.Errorf("assignment_event_id is invalid: %w", err)
	}
	if err := validateOptionalID(t.SupersedesTaskID); err != nil {
		return fmt.Errorf("supersedes_task_id is invalid: %w", err)
	}
	if t.SupersedesTaskID == t.TaskID {
		return fmt.Errorf("task cannot supersede itself")
	}
	return nil
}

// ValidCriteriaRevision checks the deployment-pinned Harness criteria token.
// It validates only the encoding; the Harness owner defines and computes the
// digest, so CORE never mirrors its inputs or formula.
func ValidCriteriaRevision(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			if char < 'a' || char > 'f' {
				return false
			}
		}
	}
	return true
}

func validateOptionalID[T interface {
	comparable
	Validate() error
}](id T) error {
	var zero T
	if id == zero {
		return nil
	}
	return id.Validate()
}

func ValidStatus(status Status) bool {
	switch status {
	case StatusQueued, StatusRunning, StatusWaiting, StatusBlocked, StatusFailed, StatusSucceeded, StatusCancelled, StatusSuperseded:
		return true
	default:
		return false
	}
}

func ValidPriority(priority Priority) bool {
	switch priority {
	case PriorityLow, PriorityNormal, PriorityHigh, PriorityCritical:
		return true
	default:
		return false
	}
}

func ValidRoute(route Route) bool {
	switch route {
	case RouteCode, RouteResearch, RouteOperations, RouteGeneral,
		RouteCHAT, RoutePLAN, RouteANALYZE, RouteWILD, RouteCODE1, RouteCODE2, RouteCODE3, RouteCODE4, RouteGAME:
		return true
	default:
		return false
	}
}

func ValidInterruptPolicy(policy InterruptPolicy) bool {
	switch policy {
	case InterruptNotifyDoneOrBlocked, InterruptSilent:
		return true
	default:
		return false
	}
}

func IsTerminal(status Status) bool {
	switch status {
	case StatusFailed, StatusSucceeded, StatusCancelled, StatusSuperseded:
		return true
	default:
		return false
	}
}

func CanTransition(from, to Status) bool {
	if from == to {
		return true
	}
	if IsTerminal(from) {
		return false
	}
	switch from {
	case StatusQueued:
		return to == StatusRunning || to == StatusFailed || to == StatusCancelled || to == StatusSuperseded
	case StatusRunning:
		return to == StatusWaiting || to == StatusBlocked || to == StatusFailed || to == StatusSucceeded || to == StatusCancelled || to == StatusSuperseded
	case StatusWaiting:
		return to == StatusQueued || to == StatusRunning || to == StatusBlocked || to == StatusCancelled || to == StatusSuperseded
	case StatusBlocked:
		return to == StatusQueued || to == StatusRunning || to == StatusFailed || to == StatusCancelled || to == StatusSuperseded
	default:
		return false
	}
}

func ShouldNotify(t Task) bool {
	if t.InterruptPolicy == InterruptSilent {
		return false
	}
	switch t.Status {
	case StatusSucceeded, StatusFailed, StatusBlocked, StatusWaiting:
		return true
	default:
		return false
	}
}

func NotificationLevelForStatus(status Status, priority Priority) NotificationLevel {
	if priority == PriorityCritical {
		return NotificationCritical
	}
	switch status {
	case StatusSucceeded:
		return NotificationDone
	case StatusFailed:
		return NotificationFailed
	case StatusBlocked, StatusWaiting:
		return NotificationBlocked
	default:
		return NotificationProgress
	}
}

func NewNotification(t Task, now time.Time) Notification {
	return Notification{
		Type: "task.notification", Level: NotificationLevelForStatus(t.Status, t.Priority), TaskID: t.TaskID,
		Title: t.Title, Assignee: t.Assignee, Route: t.Route, ModuleID: t.ModuleID, Status: t.Status,
		Summary: t.Summary, NextActions: append([]string(nil), t.NextActions...), Interrupt: ShouldNotify(t), CreatedAt: now,
	}
}
