package middleware

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/actionmanager"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/transportmanager"
	domainaction "github.com/Nyukimin/RenCrow_CORE/internal/domain/action"
	domainexecution "github.com/Nyukimin/RenCrow_CORE/internal/domain/execution"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/llm"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	domaintransport "github.com/Nyukimin/RenCrow_CORE/internal/domain/transport"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

type actionProvider struct {
	inner     llm.LLMProvider
	actions   *actionmanager.Manager
	tasks     *taskmanager.Manager
	transport *transportmanager.Manager
	actorID   string
}

type actionToolCallingProvider struct {
	*actionProvider
	toolInner llm.ToolCallingProvider
}

// WithActionOwner records every physical provider call through the canonical
// Action/Attempt owner while preserving whether the provider supports tools.
func WithActionOwner(inner llm.LLMProvider, actions *actionmanager.Manager) (llm.LLMProvider, error) {
	return withActionExecutionOwners(inner, actions, nil, nil, "")
}

func WithActionExecutionOwners(inner llm.LLMProvider, actions *actionmanager.Manager, tasks *taskmanager.Manager, transport *transportmanager.Manager, actorID string) (llm.LLMProvider, error) {
	if tasks == nil || transport == nil || strings.TrimSpace(actorID) == "" {
		return nil, errors.New("LLM Task transport owners and actor_id are required")
	}
	return withActionExecutionOwners(inner, actions, tasks, transport, strings.TrimSpace(actorID))
}

func withActionExecutionOwners(inner llm.LLMProvider, actions *actionmanager.Manager, tasks *taskmanager.Manager, transport *transportmanager.Manager, actorID string) (llm.LLMProvider, error) {
	if inner == nil {
		return nil, errors.New("LLM provider is required")
	}
	if actions == nil {
		return nil, errors.New("LLM Action owner is required")
	}
	base := &actionProvider{inner: inner, actions: actions, tasks: tasks, transport: transport, actorID: actorID}
	if toolInner, ok := inner.(llm.ToolCallingProvider); ok {
		return &actionToolCallingProvider{actionProvider: base, toolInner: toolInner}, nil
	}
	return base, nil
}

func (p *actionProvider) Name() string {
	return p.inner.Name()
}

func (p *actionProvider) Generate(ctx context.Context, req llm.GenerateRequest) (response llm.GenerateResponse, resultErr error) {
	ownedCtx, finish, err := p.begin(ctx, "generate")
	if err != nil {
		return llm.GenerateResponse{}, err
	}
	response, resultErr = p.inner.Generate(ownedCtx, req)
	resultErr = finish(resultErr)
	return response, resultErr
}

func (p *actionToolCallingProvider) Chat(ctx context.Context, req llm.ChatRequest) (response llm.ChatResponse, resultErr error) {
	ownedCtx, finish, err := p.begin(ctx, "chat")
	if err != nil {
		return llm.ChatResponse{}, err
	}
	response, resultErr = p.toolInner.Chat(ownedCtx, req)
	resultErr = finish(resultErr)
	return response, resultErr
}

func (p *actionProvider) begin(ctx context.Context, operation string) (context.Context, func(error) error, error) {
	identity, err := domainexecution.IdentityFromContext(ctx)
	ownsRun := false
	if err != nil {
		if p.tasks == nil || p.actorID == "" {
			return nil, nil, fmt.Errorf("LLM execution identity: %w", err)
		}
		task, run, startErr := p.tasks.CreateAndStartRun(ctx, domaintask.Task{
			Title:    "LLM provider call",
			Route:    domaintask.RouteGeneral,
			OwnerID:  p.actorID,
			Assignee: p.actorID,
			ReadOnly: true,
		}, domaintask.SharedRoleContext{CurrentPlan: "execute canonical LLM provider operation"})
		if startErr != nil {
			return nil, nil, fmt.Errorf("start LLM run: %w", startErr)
		}
		identity = domainexecution.Identity{TaskID: task.TaskID, RunID: run.RunID, TraceID: modulecore.NewTraceID()}
		identityCtx, bindErr := domainexecution.WithIdentity(ctx, identity.TaskID, identity.RunID, identity.TraceID)
		if bindErr != nil {
			return nil, nil, p.tasks.AbortStartedRun(ctx, identity.TaskID, identity.RunID, p.actorID, bindErr)
		}
		ctx = identityCtx
		ownsRun = true
	}
	name := strings.TrimSpace(p.inner.Name())
	if name == "" {
		name = "unknown"
	}
	action, attempt, err := p.actions.CreateAction(ctx, actionmanager.CreateInput{
		TaskID: identity.TaskID,
		RunID:  identity.RunID,
		Kind:   domainaction.KindLLM,
		Name:   "llm." + name + "." + operation,
	})
	if err != nil {
		err = fmt.Errorf("create LLM action: %w", err)
		if ownsRun {
			// The Run this call started holds an execution slot, and no Action
			// exists to close it later.
			return nil, nil, p.tasks.AbortStartedRun(ctx, identity.TaskID, identity.RunID, p.actorID, err)
		}
		return nil, nil, err
	}
	// finish closes the Attempt and Action, and the Run when this call started
	// it. If the Attempt cannot be closed the Run stays open with it.
	finish := func(callErr error) error {
		completed := "LLM " + operation + " completed"
		if closed, err := p.actions.CloseAttempt(ctx, action.ActionID, attempt.AttemptID, actionmanager.AttemptOutcomeOf(callErr, completed), callErr); !closed {
			// Keep the failed persistence boundary observable even when an
			// upstream caller intentionally ignores a provider error. Do not
			// log a provider failure body or its private request content.
			if callErr == nil {
				log.Printf("[LLM][settlement] attempt_close_failed task_id=%s run_id=%s action_id=%s attempt_id=%s error=%q", identity.TaskID, identity.RunID, action.ActionID, attempt.AttemptID, err)
			} else {
				log.Printf("[LLM][settlement] attempt_close_failed task_id=%s run_id=%s action_id=%s attempt_id=%s provider_error_redacted=true", identity.TaskID, identity.RunID, action.ActionID, attempt.AttemptID)
			}
			return err
		}
		if !ownsRun {
			return callErr
		}
		err := p.tasks.CloseStartedRun(ctx, identity.TaskID, identity.RunID, p.actorID, taskmanager.RunOutcomeOf(callErr, completed), callErr)
		if errors.Is(err, taskmanager.ErrStartedRunNotClosed) && !errors.Is(callErr, taskmanager.ErrStartedRunNotClosed) {
			if callErr == nil {
				log.Printf("[LLM][settlement] run_close_failed task_id=%s run_id=%s action_id=%s error=%q", identity.TaskID, identity.RunID, action.ActionID, err)
			} else {
				log.Printf("[LLM][settlement] run_close_failed task_id=%s run_id=%s action_id=%s provider_error_redacted=true close_error_code=%s", identity.TaskID, identity.RunID, action.ActionID, taskmanager.StartedRunCloseErrorCode(err))
			}
		}
		return err
	}
	ownedCtx, err := domainexecution.WithChildBoundActionAttempt(ctx, action.ActionID, attempt.AttemptID)
	if err != nil {
		return nil, nil, finish(err)
	}
	if p.transport != nil {
		ownedCtx, err = domaintransport.WithReceiptOwner(ownedCtx, p.transport)
		if err != nil {
			return nil, nil, finish(err)
		}
	}
	return ownedCtx, finish, nil
}
