package agentheartbeat

import (
	"context"

	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
)

// TryAcquireBackground is the admission boundary for legacy autonomous
// Heartbeat owners, not a direct conversation. They must not reserve a slot
// just because a normal scheduler scan has not started yet. Probe the actual
// scoped BOARD source under the same per-actor scan ownership; no claim,
// processing, cancellation or durable mutation occurs during discovery.
//
// A legacy owner is not generally replay-safe once admitted. The returned
// release stays owned by that existing task through durable finalization.
// This admission function does not pretend that an opaque, running owner has
// reached a checkpoint and does not interrupt it.
func (s *Scheduler) TryAcquireBackground(ctx context.Context, actor string) (func(), bool, error) {
	release, _, found, err := s.tryAcquireLegacyBackground(ctx, actor, false)
	return release, found, err
}

// TryAcquireCheckpointedBackground is only for an owner with an explicit
// durable safe-yield contract. A closed channel asks that owner to finish its
// current atomic work unit and relinquish the slot; it is not context cancel.
func (s *Scheduler) TryAcquireCheckpointedBackground(ctx context.Context, actor string) (func(), <-chan struct{}, bool, error) {
	return s.tryAcquireLegacyBackground(ctx, actor, true)
}

func (s *Scheduler) tryAcquireLegacyBackground(ctx context.Context, actor string, checkpointed bool) (func(), <-chan struct{}, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, false, err
	}
	if s == nil {
		return nil, nil, false, ErrSchedulerClosed
	}
	s.mu.Lock()
	state := s.agents[actor]
	if state == nil {
		s.mu.Unlock()
		return nil, nil, false, ErrUnknownActor
	}
	if s.closed {
		s.mu.Unlock()
		return nil, nil, false, ErrSchedulerClosed
	}
	if s.automaticPausedLocked(actor) || state.gameGroup != nil || state.gameController != nil ||
		state.scanning || state.active != nil || len(state.waiters) != 0 || state.pendingWake {
		s.mu.Unlock()
		return nil, nil, false, nil
	}
	if s.sources.Board == nil {
		if s.sources.IdleRequiresBoard {
			s.mu.Unlock()
			return nil, nil, false, nil
		}
		lease := s.reserveLegacyBackgroundLocked(state, checkpointed)
		s.mu.Unlock()
		return s.finishLegacyBackgroundAdmission(ctx, lease)
	}

	scanCtx, cancel := context.WithCancel(ctx)
	state.scanGeneration++
	generation := state.scanGeneration
	state.scanning = true
	state.scanCancel = cancel
	state.scanTick = state.seriesTick
	s.signalChangedLocked()
	s.mu.Unlock()

	// Exactly one ordinary discovery, using the existing timeout and source
	// owner. No direct inbox fetch, new scheduler, or stale cache is introduced.
	work, found, err := s.ask(s.sources.Board, scanCtx, actor)
	canceled := scanCtx.Err() != nil
	// A witnessed retry that expires before the lock is acquired is now
	// ready for a fresh BOARD scan, not permission for lower work.
	pendingRetry := !work.PendingBoardRetryUntil.IsZero()
	cancel()

	s.mu.Lock()
	state = s.agents[actor]
	// While scanning was true, regular Tick/Wake could only coalesce a scan
	// or cancel this generation. A foreground acquisition invalidates it.
	dirty := state.scanDirty
	next, nextTick, nextIdle := state.nextScan, state.nextScanTick, state.nextScanAllowIdle
	state.scanning = false
	state.scanCancel = nil
	state.scanDirty = false
	state.nextScan = nil
	state.nextScanTick = 0
	state.nextScanAllowIdle = false
	ready := !found && !pendingRetry && err == nil && !canceled &&
		ctx.Err() == nil && !s.closed && !s.automaticPausedLocked(actor) &&
		state.scanGeneration == generation && !dirty && !state.pendingWake &&
		state.active == nil && state.gameGroup == nil && state.gameController == nil && len(state.waiters) == 0
	var lease *reservation
	if ready {
		lease = s.reserveLegacyBackgroundLocked(state, checkpointed)
	}
	s.signalChangedLocked()
	s.mu.Unlock()

	if lease != nil {
		return s.finishLegacyBackgroundAdmission(ctx, lease)
	}
	if err != nil && !canceled {
		s.reportError(actor, "legacy-background-board-discovery", err, ctx)
	}
	// Forward a coalesced normal scan, or a wake if we observed pending work.
	// At startup Wake retains the hint until Start's first sweep. No work is
	// executed by this refused legacy admission.
	if next != nil && next.Err() == nil {
		s.kickScanMode(next, actor, nextTick, nextIdle)
	} else if found || pendingRetry || err != nil {
		_ = s.Wake(actor)
	}
	if ctx.Err() != nil {
		return nil, nil, false, ctx.Err()
	}
	return nil, nil, false, nil
}

func (s *Scheduler) reserveLegacyBackgroundLocked(state *agentState, checkpointed bool) *reservation {
	lease := &reservation{
		scheduler:        s,
		actor:            state.actor,
		priority:         domaintask.PriorityLow,
		legacyBackground: true,
		stop:             make(chan struct{}),
	}
	if checkpointed {
		lease.background = true
		lease.source = workSourceLegacy
		lease.activityKind = ActivityKindRoutine
		lease.cooperativeDrain = true
	}
	state.active = lease
	s.signalChangedLocked()
	return lease
}

func (s *Scheduler) finishLegacyBackgroundAdmission(ctx context.Context, lease *reservation) (func(), <-chan struct{}, bool, error) {
	release := s.releaseFunc(lease)
	if err := ctx.Err(); err != nil {
		release()
		return nil, nil, false, err
	}
	return release, lease.stop, true, nil
}
