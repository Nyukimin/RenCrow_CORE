package agentheartbeat

import "context"

// CanContinueBoardBatch is a scheduler-owned admission observation for one
// additional thread child of the existing exclusive BOARD reservation. A
// caller must check immediately before each bounded child launch and join all
// already admitted children before returning Work.Run. A foreground arrival
// after the observation can stop further refill, but never steals the held
// actor reservation or cancels an admitted child's finalization.
func (s *Scheduler) CanContinueBoardBatch(ctx context.Context, actor string) bool {
	return s.canContinueBoardBatch(ctx, actor, false)
}
func (s *Scheduler) CanContinueOwnerBoardBatch(ctx context.Context, actor string) bool {
	return s.canContinueBoardBatch(ctx, actor, true)
}
func (s *Scheduler) canContinueBoardBatch(ctx context.Context, actor string, requireOwner bool) bool {
	if s == nil || ctx == nil || ctx.Err() != nil || actor == "" {
		return false
	}
	lease, ok := ctx.Value(reservationContextKey{}).(*reservation)
	if !ok || lease == nil || lease.scheduler != s || lease.actor != actor {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.agents[actor]
	if requireOwner && (!s.controlInitialized || !s.sources.BoardBatchActors[actor] || s.requestedBoardThreadSlotsLocked(actor) != 2) {
		return false
	}
	return ctx.Err() == nil && !s.closed && !s.actorDisabledLocked(actor) && !s.automaticPausedLocked(actor) && state != nil &&
		state.active == lease && lease.background && !lease.idle &&
		lease.source == workSourceBoard && lease.activityKind == ActivityKindBoard &&
		!lease.stopClosed && len(state.waiters) == 0 &&
		state.gameGroup == nil && state.gameController == nil && state.pendingGameControllerID == ""
}
