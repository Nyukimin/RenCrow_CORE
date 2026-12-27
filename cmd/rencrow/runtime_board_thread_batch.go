package main

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/boardcommunication"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
)

// No production wiring exists for this isolated two-slot policy. The existing
// actor-exclusive scheduler reservation is retained around the entire batch.
// A future owner must establish safe provider capacity and isolated agent
// side effects before enabling it. All child items use the existing canonical
// BOARD runner and authoritative claim/accept/outcome/ACK.
type boardThreadBatchPolicy struct {
	limit          int
	rescanInterval time.Duration // zero uses the ordinary heartbeat interval
	canContinue    func(context.Context, string) bool
}
type boardThreadBatchLane struct{ channel, thread string }
type boardThreadBatchCandidate struct {
	item     boardcommunication.InboxItem
	priority domaintask.Priority
}

func (c boardThreadBatchCandidate) lane() boardThreadBatchLane {
	return boardThreadBatchLane{channel: c.item.ChannelID, thread: c.item.ThreadID}
}
func boardThreadBatchEarlier(a, b boardcommunication.InboxItem) bool {
	return a.CreatedAt.Before(b.CreatedAt) || (a.CreatedAt.Equal(b.CreatedAt) && a.ItemID < b.ItemID)
}

// The Inbox metadata supplies pinned channel+thread ID, not canonical thread
// creation time/sequence. This provisional key is used ONLY for conservative
// exclusion (never authorization). Runner performs exact canonical read before
// claim, resolves the durable thread identity and uses the existing session.
func (c *boardCommunicationComposition) threadBatchHeads(ctx context.Context, actor string) ([]boardThreadBatchCandidate, error) {
	return c.threadBatchHeadsWithRetryHint(ctx, actor, nil)
}

func (c *boardCommunicationComposition) threadBatchHeadsWithRetryHint(ctx context.Context, actor string, retryHint *agentheartbeat.Work) ([]boardThreadBatchCandidate, error) {
	if err := c.validateScheduledBoardWork(ctx, actor); err != nil {
		return nil, err
	}
	deferUntil, structural, yield := c.boardInboxSelectionSnapshot()
	heads := map[boardThreadBatchLane]boardThreadBatchCandidate{}
	ambiguous := map[boardThreadBatchLane]bool{}
	seenIDs := map[string]bool{}
	cursors := map[string]bool{}
	cursor := ""
	for pageNo := 0; pageNo < 256; pageNo++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		page, err := c.boardClient.Inbox(ctx, boardcommunication.PageRequest{Limit: boardInboxPageSize, Cursor: cursor})
		if err != nil {
			return nil, err
		}
		for _, i := range page.Items {
			if !scheduledBoardInboxCandidate(c.deps.InboxScope, i) {
				continue
			}
			if i.ItemID == "" || i.ThreadID == "" || i.ChannelID == "" || i.CreatedAt.IsZero() || seenIDs[i.ItemID] {
				return nil, ErrBoardInboxCanonicalMismatch
			}
			seenIDs[i.ItemID] = true
			if len(seenIDs) > boardInboxQueueSnapshotLimit {
				return nil, ErrBoardInboxCursorStalled
			}
			priority, eligible, err := c.scheduledBoardInboxPriority(ctx, i)
			if err != nil {
				return nil, err
			}
			if !eligible {
				continue
			}
			a := boardThreadBatchCandidate{item: i, priority: priority}
			b, found := heads[a.lane()]
			if !found || i.CreatedAt.Before(b.item.CreatedAt) {
				heads[a.lane()] = a
				ambiguous[a.lane()] = false
			} else if i.CreatedAt.Equal(b.item.CreatedAt) {
				// Inbox does not expose canonical sequence. Equal timestamps
				// cannot prove which precedes; keep this lane unadmitted.
				ambiguous[a.lane()] = true
			}
		}
		if page.NextCursor == "" {
			now := time.Now().UTC()
			out := make([]boardThreadBatchCandidate, 0, len(heads))
			for _, a := range heads {
				// A deferred or failed head blocks only its own thread. We don't skip
				// the head and accidentally process a later message in the same thread.
				if ambiguous[a.lane()] {
					continue
				}
				if due := deferUntil[a.item.ItemID]; due.After(now) {
					noteScheduledBoardRetryHint(retryHint, a.priority, due, structural[a.item.ItemID])
					continue
				}
				out = append(out, a)
			}
			sort.Slice(out, func(i, j int) bool {
				a, b := out[i], out[j]
				if yield && structural[a.item.ItemID] != structural[b.item.ItemID] {
					return !structural[a.item.ItemID]
				}
				if a.priority != b.priority {
					return boardInboxPriorityHigher(a.priority, b.priority)
				}
				return boardThreadBatchEarlier(a.item, b.item)
			})
			return out, nil
		}
		if page.NextCursor == cursor || cursors[page.NextCursor] {
			return nil, ErrBoardInboxCursorStalled
		}
		cursors[cursor] = true
		cursor = page.NextCursor
	}
	return nil, ErrBoardInboxCursorStalled
}

const boardThreadBatchMaxItems = 16

// planThreadBatchWork is callable as an actual Scheduler Sources.Board. The
// policy is explicit; zero/unknown/over-capacity admission is refused. Nothing
// in production constructs this policy until actual engine and actor mutation
// safety are established. Discovery does not claim, read a thread, or ACK.
func (c *boardCommunicationComposition) planThreadBatchWork(ctx context.Context, actor string, policy boardThreadBatchPolicy) (agentheartbeat.Work, bool, error) {
	if policy.limit < 1 || policy.limit > 2 || policy.canContinue == nil {
		return agentheartbeat.Work{}, false, ErrBoardCommunicationCompositionUnavailable
	}
	var retryHint agentheartbeat.Work
	heads, err := c.threadBatchHeadsWithRetryHint(ctx, actor, &retryHint)
	if err != nil {
		return agentheartbeat.Work{}, false, err
	}
	if len(heads) == 0 {
		return retryHint, false, nil
	}
	highest := heads[0].priority
	for _, h := range heads[1:] {
		if boardInboxPriorityHigher(h.priority, highest) {
			highest = h.priority
		}
	}
	return agentheartbeat.Work{
		ID: "board-thread-batch:" + heads[0].item.ItemID, Priority: highest, CreatedAt: heads[0].item.CreatedAt.UTC(),
		// Do not label the batch cooperative-drain safe until the real owner
		// and tool/engine receipts establish that contract. No goroutine outlives
		// this actor lease; close/drain prevents further admissions.
		Run: func(runCtx context.Context, stop <-chan struct{}) error {
			return c.runThreadBatch(runCtx, stop, actor, policy)
		},
	}, true, nil
}

type boardBatchResult struct {
	lane boardThreadBatchLane
	err  error
}

func (c *boardCommunicationComposition) runThreadBatch(ctx context.Context, stop <-chan struct{}, actor string, policy boardThreadBatchPolicy) error {
	if policy.limit < 1 || policy.limit > 2 || policy.canContinue == nil {
		return ErrBoardCommunicationCompositionUnavailable
	}
	running := map[boardThreadBatchLane]bool{}
	started := map[string]bool{}
	results := make(chan boardBatchResult, policy.limit)
	var errs []error
	admit := func() bool {
		return ctx.Err() == nil && !boardWorkStopRequested(stop) && policy.canContinue(ctx, actor)
	}
	for {
		if len(started) < boardThreadBatchMaxItems && len(running) < policy.limit && admit() {
			// Re-read the scoped complete queue at admission; no stale discovery
			// authority. On error close further admission and wait existing children.
			heads, err := c.threadBatchHeads(ctx, actor)
			if err != nil {
				errs = append(errs, err)
				policy.canContinue = func(context.Context, string) bool { return false }
			} else {
				for _, h := range heads {
					lane := h.lane()
					if running[lane] || started[h.item.ItemID] {
						continue
					}
					if len(started) >= boardThreadBatchMaxItems || len(running) >= policy.limit || !admit() {
						break
					}
					running[lane] = true
					started[h.item.ItemID] = true
					work := c.scheduledBoardInboxWork(h.item, h.priority)
					go func(lane boardThreadBatchLane, work agentheartbeat.Work) {
						// Contain a child panic without falsely settling or dropping its durable item.
						var err error
						defer func() {
							if recover() != nil {
								err = errors.New("BOARD thread runner panicked")
							}
							results <- boardBatchResult{lane: lane, err: err}
						}()
						err = work.Run(ctx, stop)
					}(lane, work)
				}
			}
		}
		if len(running) == 0 {
			return errors.Join(errs...)
		}
		// Existing actor-wide foreground/game exclusion is retained until every
		// started child leaves. A slow child does not block completion/refill of
		// a different lane; the original thread remains exclusively occupied.
		var r boardBatchResult
		if len(running) < policy.limit && len(started) < boardThreadBatchMaxItems && admit() {
			// A free lane can accept a thread arriving after the batch
			// initially began. Use the ordinary heartbeat cadence, never
			// poll a full/stopping actor. Explicit shorter fixture cadence
			// exists only for deterministic CPU-only tests.
			interval := policy.rescanInterval
			if interval <= 0 {
				interval = agentheartbeat.Interval
			}
			timer := time.NewTimer(interval)
			select {
			case r = <-results:
				timer.Stop()
			case <-timer.C:
				continue
			case <-stop:
				timer.Stop()
				continue
			case <-ctx.Done():
				timer.Stop()
				continue
			}
		} else {
			r = <-results
		}
		delete(running, r.lane)
		if r.err != nil {
			errs = append(errs, r.err)
		}
	}
}
