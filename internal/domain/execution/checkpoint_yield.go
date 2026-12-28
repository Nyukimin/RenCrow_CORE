package execution

import (
	"context"
	"errors"
)

// ErrCheckpointYield means an owner reached an explicit durable boundary and
// chose to leave the remaining work unstarted. It is not cancellation,
// timeout, an unknown external outcome, or permission to repeat side effects.
var ErrCheckpointYield = errors.New("background owner yielded at durable checkpoint")

type checkpointYieldKey struct{}

// WithCheckpointYield carries a trusted scheduler handoff signal into a
// checkpoint-capable owner. Closing stop must never cancel the context or an
// in-progress external operation.
func WithCheckpointYield(ctx context.Context, stop <-chan struct{}) context.Context {
	if stop == nil {
		return ctx
	}
	return context.WithValue(ctx, checkpointYieldKey{}, stop)
}

// CheckpointYield checks the trusted signal ONLY at a boundary the calling
// owner has independently made durable and safely resumable.
func CheckpointYield(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	if stop, ok := ctx.Value(checkpointYieldKey{}).(<-chan struct{}); ok {
		select {
		case <-stop:
			return ErrCheckpointYield
		default:
		}
	}
	return nil
}
