package main

import (
	"context"
	"errors"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/boardcommunication"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	"testing"
	"time"
)

// Reproduce the deployed contract on the exact old CORE revision: BOARD
// shared-channel access can supply an old delivered item whose participant
// tuple lacks the recipient. It must not be ACKed or accepted by CORE. The
// new structural yield permits newer work even when the retry has expired
// during scheduler unavailability. A real successful recheck can settle it.
func TestStaleBoardInboxCanonicalMismatchFairYieldAndRepairWithoutFalseAck(t *testing.T) {
	pin := boardInboxTestPin()
	pin.PrincipalID = "shiro"
	h := newBoardInboxWireHarness(t, pin)
	older := boardInboxTestItem("fixture-old", "fixture-old-message", pin.CutoverAt.Add(time.Second), "fixture old")
	newer := boardInboxTestItem("fixture-new", "fixture-new-message", pin.CutoverAt.Add(2*time.Second), "fixture new")
	older.ThreadID = "fixture-old-thread"
	newer.ThreadID = "fixture-new-thread"
	older.Recipients = []string{"shiro"}
	newer.Recipients = []string{"shiro"}
	h.inbox = func(_ int, cursor string) boardcommunication.InboxPage {
		if cursor != "" {
			return boardcommunication.InboxPage{}
		}
		return boardcommunication.InboxPage{Items: []boardcommunication.InboxItem{older, newer}}
	}
	oldThread := boardInboxTestThread(older, "request", "")
	oldThread.Thread.Participants = []string{"peer-alpha"} // old membership bug
	h.threadByID[older.ThreadID] = oldThread
	newThread := boardInboxTestThread(newer, "request", "")
	newThread.Thread.Participants = []string{"shiro", "peer-alpha"}
	h.threadByID[newer.ThreadID] = newThread
	h.allowInboxItems(older.ItemID, newer.ItemID)
	h.claimResults = []boardcommunication.ClaimResult{boardInboxClaimResult(newer, "claimed"), boardInboxClaimResult(older, "claimed")}
	scope := boardInboxTestScope(pin)
	scope.ResponderActorID = "shiro"
	owner := newBoardInboxTestOwner(h.trace, pin)
	owner.outcomeAfterProcess = true
	c := &boardCommunicationComposition{
		deps:        boardCommunicationCompositionDeps{Store: &boardCompositionStoreFake{pin: pin}, Client: h.client, Pin: pin, InboxScope: scope, ActorID: "shiro", Now: func() time.Time { return pin.CutoverAt.Add(time.Hour) }, AllowedChannelIDs: []string{"channel-alpha"}, AllowedPeerIDs: []string{"peer-alpha"}},
		boardClient: h.client, peerOwner: owner,
	}
	ctx := context.Background()
	work, found, err := c.PlanScheduledBoardWork(ctx, "shiro")
	if err != nil || !found || work.ID != "board-inbox:"+older.ItemID || work.Priority != domaintask.PriorityNormal {
		t.Fatalf("old not selected first: found=%v err=%v", found, err)
	}
	if err = work.Run(ctx, make(chan struct{})); !errors.Is(err, ErrBoardInboxCanonicalMismatch) {
		t.Fatalf("old canonical mismatch not reproduced: %v", err)
	}
	if h.claimCalls != 0 || h.ackCalls != 0 || owner.acceptCalls != 0 || owner.processCalls != 0 {
		t.Fatal("mismatched old request caused claim/ACK/accept/process")
	}
	due, failed, yield := c.boardInboxSelectionSnapshot()
	if !failed[older.ItemID] || !yield || !due[older.ItemID].After(time.Now().UTC().Add(boardInboxStructuralRetryBase-10*time.Second)) || due[older.ItemID].After(time.Now().UTC().Add(boardInboxStructuralRetryBase+5*time.Second)) {
		t.Fatal("expected structural retry isolation")
	}
	work, found, err = c.PlanScheduledBoardWork(ctx, "shiro")
	if err != nil || !found || work.ID != "board-inbox:"+newer.ItemID {
		t.Fatalf("new request not selected while old deferred: %v", err)
	}
	// Discard the plan as a scheduler may. Simulate elapsed wall-clock without
	// waiting. A delayed actor must still give the normal request a turn.
	c.deferredMu.Lock()
	c.deferredInboxItems[older.ItemID] = time.Now().Add(-time.Second)
	c.deferredMu.Unlock()
	work, found, err = c.PlanScheduledBoardWork(ctx, "shiro")
	if err != nil || !found || work.ID != "board-inbox:"+newer.ItemID {
		t.Fatal("expired structural retry starved valid new work")
	}
	if err = work.Run(ctx, make(chan struct{})); err != nil {
		t.Fatalf("valid normal request failed: %v", err)
	}
	if h.claimCalls != 1 || h.ackCalls != 1 || len(h.claimItemIDs) != 1 || h.claimItemIDs[0] != newer.ItemID || h.ackItemIDs[0] != newer.ItemID || owner.processCalls != 1 {
		t.Fatal("only the new valid request should have been processed/ACKed")
	}
	_, failed, yield = c.boardInboxSelectionSnapshot()
	if !failed[older.ItemID] || yield {
		t.Fatal("old debt was lost, or ordinary opportunity was not consumed")
	}
	// The legitimate BOARD owner repairs membership later; the original
	// delivery remains intact and processing uses its same canonical input.
	oldThread.Thread.Participants = []string{"shiro", "peer-alpha"}
	h.threadByID[older.ThreadID] = oldThread
	h.inbox = func(_ int, _ string) boardcommunication.InboxPage {
		return boardcommunication.InboxPage{Items: []boardcommunication.InboxItem{older}}
	}
	owner.acceptedFound = false
	work, found, err = c.PlanScheduledBoardWork(ctx, "shiro")
	if err != nil || !found || work.ID != "board-inbox:"+older.ItemID {
		t.Fatal("repaired debt was permanently excluded")
	}
	if err = work.Run(ctx, make(chan struct{})); err != nil {
		t.Fatalf("repaired canonical request failed: %v", err)
	}
	if h.claimCalls != 2 || h.ackCalls != 2 || h.claimItemIDs[1] != older.ItemID || h.ackItemIDs[1] != older.ItemID {
		t.Fatal("repaired request was not processed through normal receipt path")
	}
	_, failed, yield = c.boardInboxSelectionSnapshot()
	if len(failed) != 0 || yield {
		t.Fatal("settled structural retry state not cleared")
	}
}

func TestBoardStructuralBackoffBoundAndTransientSeparation(t *testing.T) {
	c := &boardCommunicationComposition{}
	c.deferBoardInboxItem("transient", time.Now().UTC().Add(time.Second))
	_, failed, yield := c.boardInboxSelectionSnapshot()
	if len(failed) != 0 || yield {
		t.Fatal("transient error became structural")
	}
	for i, want := range []time.Duration{5 * time.Minute, 10 * time.Minute, 20 * time.Minute, 30 * time.Minute, 30 * time.Minute} {
		c.deferStructuralBoardInboxItem("fixture")
		due, failed, yield := c.boardInboxSelectionSnapshot()
		actual := time.Until(due["fixture"])
		if !failed["fixture"] || !yield || actual < want-time.Second || actual > want+time.Second {
			t.Fatalf("attempt %d backoff wrong: %s", i+1, actual)
		}
	}
	// Unrelated legitimate work consumes a yield; it never clears old debt.
	c.beginScheduledBoardInboxItem("regular")
	_, failed, yield = c.boardInboxSelectionSnapshot()
	if !failed["fixture"] || yield {
		t.Fatal("ordinary start incorrectly settled failed item")
	}
	c.clearDeferredBoardInboxItem("fixture")
	_, failed, _ = c.boardInboxSelectionSnapshot()
	if len(failed) != 0 {
		t.Fatal("settled structural state retained")
	}
}
