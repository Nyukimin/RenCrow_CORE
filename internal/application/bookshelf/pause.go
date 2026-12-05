package bookshelf

import (
	"context"
	"fmt"
)

// MarkInterrupted preserves the failing unit as the reader's next position.
// A stale run cannot overwrite the state of a later successful commit.
func (s *Service) MarkInterrupted(ctx context.Context, reader, edition, unit, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.load()
	if err != nil {
		return err
	}
	key := stateKey(reader, edition)
	state, ok := p.States[key]
	if !ok {
		return fmt.Errorf("reading state missing for interrupted task")
	}
	if state.Cursor >= len(state.Edition.Units) || state.Edition.Units[state.Cursor].ID != unit {
		return nil
	}
	state.Status, state.FailureReason = "interrupted", reason
	p.States[key] = state
	return s.save(p)
}
