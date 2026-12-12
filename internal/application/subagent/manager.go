package subagent

import (
	"context"
	"fmt"
	"log"
	"runtime"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/toolloop"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/agent"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/capability"
	domainexecution "github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	domainsuperagent "github.com/Nyukimin/RenCrow_CORE/internal/domain/superagent"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

const defaultSystemPrompt = "You are a helpful assistant. Use the provided tools to complete the task."

type superAgentContextKey struct{}

type superAgentRuntimeContext struct {
	TaskID               modulecore.TaskID
	RunID                modulecore.RunID
	ActorID              string
	TraceID              modulecore.TraceID
	CausationEventID     modulecore.EventID
	Scope                []string
	Tools                []string
	TerminationCondition string
}

// SuperAgentRecorder は subagent 実行を SuperAgent Harness 台帳へ記録する最小インターフェース。
type SuperAgentRecorder interface {
	SaveSubagentTask(ctx context.Context, item domainsuperagent.SubagentTask) error
	modulecore.EventAppender
}

// ManagerOption は Manager の追加設定オプション
type ManagerOption func(*Manager)

// WithToolRegistry は ToolRegistry を Manager に注入する（Phase 4）
// RunSync 毎に登録済みツールを toolDefs に動的マージする
func WithToolRegistry(reg capability.ToolRegistry) ManagerOption {
	return func(m *Manager) {
		m.registry = reg
	}
}

// WithSuperAgentRecorder は subagent 実行の開始 / 完了 / 失敗を SuperAgent 台帳へ保存する。
func WithSuperAgentRecorder(recorder SuperAgentRecorder) ManagerOption {
	return func(m *Manager) {
		m.superAgentRecorder = recorder
	}
}

// WithSuperAgentRuntime は Task owner が発行した実 Agent の Task / Run 接続情報を context に載せる。
func WithSuperAgentRuntime(
	ctx context.Context,
	taskID modulecore.TaskID,
	runID modulecore.RunID,
	actorID string,
	traceID modulecore.TraceID,
	causationEventID modulecore.EventID,
	scope []string,
	tools []string,
	terminationCondition string,
) context.Context {
	return context.WithValue(ctx, superAgentContextKey{}, superAgentRuntimeContext{
		TaskID:               taskID,
		RunID:                runID,
		ActorID:              strings.TrimSpace(actorID),
		TraceID:              traceID,
		CausationEventID:     causationEventID,
		Scope:                cleanStrings(scope),
		Tools:                cleanStrings(tools),
		TerminationCondition: strings.TrimSpace(terminationCondition),
	})
}

// Manager はサブエージェントタスクの実行を管理する
type Manager struct {
	provider           llm.ToolCallingProvider
	toolRunner         tool.RunnerV2
	toolDefs           []llm.ToolDefinition
	loopConfig         toolloop.Config
	registry           capability.ToolRegistry // Phase 4: 動的ツール読込用（nil = 無効）
	onRegistryError    func(error)             // Phase 4: ToolRegistry エラー通知用（nil を許容）
	superAgentRecorder SuperAgentRecorder
}

// NewManager は新しい Manager を作成する
func NewManager(
	provider llm.ToolCallingProvider,
	toolRunner tool.RunnerV2,
	toolDefs []llm.ToolDefinition,
	loopConfig toolloop.Config,
	opts ...ManagerOption,
) *Manager {
	m := &Manager{
		provider:   provider,
		toolRunner: toolRunner,
		toolDefs:   toolDefs,
		loopConfig: loopConfig,
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// SetRegistryErrorHandler は ToolRegistry エラー発生時に呼ばれるコールバックを設定する。
// 主に Viewer SSE でエラーを通知するために orchestrator から注入する。
func (m *Manager) SetRegistryErrorHandler(fn func(error)) {
	m.onRegistryError = fn
}

// SetSuperAgentRecorder は runtime 初期化後に SuperAgent 台帳レコーダーを注入する。
func (m *Manager) SetSuperAgentRecorder(recorder SuperAgentRecorder) {
	m.superAgentRecorder = recorder
}

// subagentChatMessages builds the first messages of the tool loop. A typed
// PromptContext is passed through unchanged (role, content, type and metadata),
// so the Gateway can tell the static Character/Stable blocks from the per-turn
// Recall/Variable blocks and keep the leading system message stable across
// turns and across tool-loop iterations. Without a PromptContext the legacy
// pair of SystemPrompt and Instruction is used.
func subagentChatMessages(task agent.SubagentTask) []llm.ChatMessage {
	if len(task.PromptContext) == 0 {
		systemPrompt := task.SystemPrompt
		if systemPrompt == "" {
			systemPrompt = defaultSystemPrompt
		}
		return []llm.ChatMessage{
			{Role: "system", Content: systemPrompt, Type: llm.PromptContextCharacter},
			{Role: "user", Content: task.Instruction, Type: llm.PromptContextUser},
		}
	}
	messages := make([]llm.ChatMessage, 0, len(task.PromptContext)+1)
	for _, message := range task.PromptContext {
		messages = append(messages, llm.ChatMessage{Role: message.Role, Content: message.Content, Type: message.Type, Metadata: message.Metadata})
	}
	if last := messages[len(messages)-1]; last.Role != "user" {
		messages = append(messages, llm.ChatMessage{Role: "user", Content: task.Instruction, Type: llm.PromptContextUser})
	}
	return messages
}

// RunSync はサブエージェントタスクを同期実行する
func (m *Manager) RunSync(ctx context.Context, task agent.SubagentTask) (agent.SubagentResult, error) {
	if task.Instruction == "" {
		return agent.SubagentResult{}, fmt.Errorf("instruction is required")
	}
	if ctx == nil {
		return agent.SubagentResult{}, fmt.Errorf("context is required")
	}
	runtimeCtx, hasRuntimeContext := ctx.Value(superAgentContextKey{}).(superAgentRuntimeContext)
	if hasRuntimeContext {
		if err := validateSuperAgentRuntimeContext(runtimeCtx); err != nil {
			return agent.SubagentResult{}, err
		}
		boundCtx, err := domainexecution.WithIdentity(ctx, runtimeCtx.TaskID, runtimeCtx.RunID, runtimeCtx.TraceID)
		if err != nil {
			return agent.SubagentResult{}, err
		}
		ctx = boundCtx
	}
	log.Printf("[Subagent] start agent=%s instruction_len=%d", task.AgentName, len(task.Instruction))
	record, recordCtx, err := m.newSuperAgentExecutionRecord(ctx)
	if err != nil {
		return agent.SubagentResult{}, err
	}
	if record != nil {
		if err := m.recordSuperAgentSubagentStarted(ctx, record, recordCtx); err != nil {
			return agent.SubagentResult{}, err
		}
	}

	messages := subagentChatMessages(task)

	mergedDefs := m.mergeToolDefs(ctx)
	loopCfg := m.loopConfig
	if hasRuntimeContext {
		if !runtimeCtx.TaskID.IsZero() || runtimeCtx.RunID != "" {
			loopCfg.TaskID = runtimeCtx.TaskID
			loopCfg.RunID = runtimeCtx.RunID
		}
	}
	output, err := toolloop.Run(ctx, m.provider, m.toolRunner, mergedDefs, messages, loopCfg)
	if err != nil {
		log.Printf("[Subagent] error agent=%s err=%v", task.AgentName, err)
		if record != nil {
			if recordErr := m.recordSuperAgentSubagentFinished(ctx, *record, recordCtx, "failed", err.Error()); recordErr != nil {
				return agent.SubagentResult{}, fmt.Errorf("subagent %s failed: %w; failed to record superagent subagent failure: %v", task.AgentName, err, recordErr)
			}
		}
		return agent.SubagentResult{}, fmt.Errorf("subagent %s failed: %w", task.AgentName, err)
	}
	log.Printf("[Subagent] complete agent=%s output_len=%d", task.AgentName, len(output))
	if record != nil {
		if err := m.recordSuperAgentSubagentFinished(ctx, *record, recordCtx, "completed", "Subagent completed"); err != nil {
			return agent.SubagentResult{}, err
		}
	}

	return agent.SubagentResult{
		AgentName: task.AgentName,
		Output:    output,
	}, nil
}

// mergeToolDefs は base toolDefs と ToolRegistry の登録済みツールをマージする
// base のツールが優先される（名前重複は base が勝つ）
func (m *Manager) mergeToolDefs(ctx context.Context) []llm.ToolDefinition {
	if m.registry == nil {
		return m.toolDefs
	}

	entries, err := m.registry.ListForPlatform(ctx, runtime.GOOS)
	if err != nil {
		log.Printf("[Subagent] WARN: registry list failed: %v", err)
		if m.onRegistryError != nil {
			m.onRegistryError(err)
		}
		return m.toolDefs
	}

	if len(entries) == 0 {
		return m.toolDefs
	}

	// base ツールの名前セット（重複チェック用）
	existing := make(map[string]bool, len(m.toolDefs))
	for _, d := range m.toolDefs {
		existing[d.Function.Name] = true
	}

	merged := make([]llm.ToolDefinition, len(m.toolDefs))
	copy(merged, m.toolDefs)

	for _, entry := range entries {
		if entry.Name == tool.ImageOCRToolID {
			continue // image.ocr is reserved for the CORE-owned Worker capability.
		}
		if existing[entry.Name] {
			continue // base ツールが優先
		}
		toolDef, err := capability.ParseToolDefinition(entry)
		if err != nil {
			log.Printf("[Subagent] WARN: skip registry tool %q: invalid schema: %v", entry.Name, err)
			continue
		}
		merged = append(merged, toolDef)
		existing[entry.Name] = true
	}

	return merged
}

type superAgentExecutionRecord struct {
	StartedAt      time.Time
	TraceID        modulecore.TraceID
	StartedEventID modulecore.EventID
}

func (m *Manager) newSuperAgentExecutionRecord(ctx context.Context) (*superAgentExecutionRecord, superAgentRuntimeContext, error) {
	if m.superAgentRecorder == nil {
		return nil, superAgentRuntimeContext{}, nil
	}
	if ctx == nil {
		return nil, superAgentRuntimeContext{}, fmt.Errorf("superagent runtime context is required when recorder is configured")
	}
	runtimeCtx, ok := ctx.Value(superAgentContextKey{}).(superAgentRuntimeContext)
	if !ok {
		return nil, superAgentRuntimeContext{}, fmt.Errorf("superagent runtime context is required when recorder is configured")
	}
	if err := validateSuperAgentRuntimeContext(runtimeCtx); err != nil {
		return nil, superAgentRuntimeContext{}, err
	}
	startedAt := time.Now().UTC()
	return &superAgentExecutionRecord{
		StartedAt: startedAt,
		TraceID:   runtimeCtx.TraceID,
	}, runtimeCtx, nil
}

func (m *Manager) recordSuperAgentSubagentStarted(ctx context.Context, record *superAgentExecutionRecord, runtimeCtx superAgentRuntimeContext) error {
	item := domainsuperagent.SubagentTask{
		TaskID:               runtimeCtx.TaskID,
		RunID:                runtimeCtx.RunID,
		ActorID:              runtimeCtx.ActorID,
		Task:                 "runtime delegated subagent task",
		Scope:                fallbackStrings(runtimeCtx.Scope, []string{"runtime:subagent"}),
		Tools:                runtimeCtx.Tools,
		TerminationCondition: fallbackString(runtimeCtx.TerminationCondition, "return final subagent result to parent run"),
		Status:               "running",
		CreatedAt:            record.StartedAt,
	}
	if err := m.superAgentRecorder.SaveSubagentTask(ctx, item); err != nil {
		return fmt.Errorf("failed to record superagent subagent start: %w", err)
	}
	event := modulecore.NewEventEnvelope(record.TraceID, runtimeCtx.CausationEventID, nil, "superagent", "subagent.started", record.StartedAt, map[string]any{
		"status": "running", "summary": "runtime delegated subagent task",
	})
	event.TaskID = runtimeCtx.TaskID
	event.RunID = runtimeCtx.RunID
	event.ActorKind = "agent"
	event.ActorID = runtimeCtx.ActorID
	record.StartedEventID = event.EventID
	if err := m.superAgentRecorder.Append(ctx, event); err != nil {
		return fmt.Errorf("failed to record superagent subagent start trace: %w", err)
	}
	return nil
}

func (m *Manager) recordSuperAgentSubagentFinished(ctx context.Context, record superAgentExecutionRecord, runtimeCtx superAgentRuntimeContext, status string, summary string) error {
	completedAt := time.Now().UTC()
	item := domainsuperagent.SubagentTask{
		TaskID:               runtimeCtx.TaskID,
		RunID:                runtimeCtx.RunID,
		ActorID:              runtimeCtx.ActorID,
		Task:                 "runtime delegated subagent task",
		Scope:                fallbackStrings(runtimeCtx.Scope, []string{"runtime:subagent"}),
		Tools:                runtimeCtx.Tools,
		TerminationCondition: fallbackString(runtimeCtx.TerminationCondition, "return final subagent result to parent run"),
		Status:               status,
		CreatedAt:            record.StartedAt,
		CompletedAt:          completedAt,
	}
	if err := m.superAgentRecorder.SaveSubagentTask(ctx, item); err != nil {
		return fmt.Errorf("failed to record superagent subagent %s: %w", status, err)
	}
	event := modulecore.NewEventEnvelope(record.TraceID, record.StartedEventID, nil, "superagent", "subagent."+status, completedAt, map[string]any{
		"status": status, "summary": summary,
	})
	event.TaskID = runtimeCtx.TaskID
	event.RunID = runtimeCtx.RunID
	event.ActorKind = "agent"
	event.ActorID = runtimeCtx.ActorID
	if err := m.superAgentRecorder.Append(ctx, event); err != nil {
		return fmt.Errorf("failed to record superagent subagent %s trace: %w", status, err)
	}
	return nil
}

func cleanStrings(values []string) []string {
	cleaned := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			cleaned = append(cleaned, value)
		}
	}
	return cleaned
}

func fallbackStrings(values []string, fallback []string) []string {
	if len(values) > 0 {
		return values
	}
	return fallback
}

func fallbackString(value string, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func validateSuperAgentRuntimeContext(runtimeCtx superAgentRuntimeContext) error {
	if err := runtimeCtx.TaskID.Validate(); err != nil {
		return fmt.Errorf("superagent task identity is invalid: %w", err)
	}
	if err := runtimeCtx.RunID.Validate(); err != nil {
		return fmt.Errorf("superagent run identity is invalid: %w", err)
	}
	switch runtimeCtx.ActorID {
	case "mio", "shiro", "midori", "kuro":
	default:
		return fmt.Errorf("superagent actor identity is invalid: %q", runtimeCtx.ActorID)
	}
	if err := runtimeCtx.TraceID.Validate(); err != nil {
		return fmt.Errorf("superagent trace identity is invalid: %w", err)
	}
	if err := runtimeCtx.CausationEventID.Validate(); err != nil {
		return fmt.Errorf("superagent causation event identity is invalid: %w", err)
	}
	return nil
}
