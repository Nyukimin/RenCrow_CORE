package main

import (
	"context"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/boardcommunication"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
)

func TestBoardClaimRetryRetainsNonExecutableAdmissionHintUntilDurableOutcome(t *testing.T) {
	pin := boardInboxTestPin()
	pin.PrincipalID = "shiro"
	h := newBoardInboxWireHarness(t, pin)
	item := boardInboxTestItem("fixture-claim-retry", "fixture-message", pin.CutoverAt.Add(time.Second), "synthetic singular request")
	item.Recipients = []string{"shiro"}
	h.inbox = func(int, string) boardcommunication.InboxPage {
		return boardcommunication.InboxPage{Items: []boardcommunication.InboxItem{item}}
	}
	h.thread = boardInboxTestThread(item, "request", "")
	h.thread.Thread.Participants = []string{"shiro", "peer-alpha"}
	h.allowInboxItems(item.ItemID)
	first := boardInboxClaimResult(item, "claimed")
	second := boardInboxClaimResult(item, "reacquired")
	leaseUntil := time.Now().UTC().Add(15 * time.Second)
	first.LeaseUntil = &leaseUntil
	laterLease := time.Now().UTC().Add(70 * time.Second)
	second.LeaseUntil = &laterLease
	h.claimResults = []boardcommunication.ClaimResult{first, second}
	owner := newBoardInboxTestOwner(h.trace, pin)
	scope := boardInboxTestScope(pin)
	scope.ResponderActorID = "shiro"
	c := &boardCommunicationComposition{
		deps:        boardCommunicationCompositionDeps{Store: &boardCompositionStoreFake{pin: pin}, Client: h.client, Pin: pin, InboxScope: scope, ActorID: pin.PrincipalID, Now: time.Now, AllowedChannelIDs: scope.AllowedChannelIDs, AllowedPeerIDs: scope.AllowedPeerIDs},
		boardClient: h.client, peerOwner: owner,
	}
	ctx := context.Background()
	w, found, err := c.PlanScheduledBoardWork(ctx, pin.PrincipalID)
	if err != nil || !found {
		t.Fatalf("first plan: found=%v error=%v", found, err)
	}
	if err = w.Run(ctx, make(chan struct{})); err != nil {
		t.Fatal(err)
	}
	if h.claimCalls != 1 || owner.acceptCalls != 1 || owner.processCalls != 1 || h.ackCalls != 0 {
		t.Fatal("first outcome was falsely settled")
	}
	w, found, err = c.PlanScheduledBoardWork(ctx, pin.PrincipalID)
	if err != nil || found || w.ID != "" || w.Run != nil || w.Priority != domaintask.PriorityNormal || !w.PendingBoardRetryUntil.Equal(leaseUntil) {
		t.Fatalf("deferred claim not represented as a non-executable scheduling hint: found=%v due=%v", found, w.PendingBoardRetryUntil)
	}
	// Batch policy (when separately authorized) must not bypass the deferred head.
	batch, found, err := c.planThreadBatchWork(ctx, pin.PrincipalID, boardThreadBatchPolicy{limit: 2, canContinue: func(context.Context, string) bool { return true }})
	if err != nil || found || batch.Run != nil || !batch.PendingBoardRetryUntil.Equal(leaseUntil) {
		t.Fatal("batch lost or executed deferred claim hint")
	}
	if h.claimCalls != 1 || h.ackCalls != 0 || owner.processCalls != 1 {
		t.Fatal("discovery retried/acknowledged early")
	}

	// Simulate the time at which BOARD's original lease has expired. The
	// scheduling hint is not a claim or permission to act before this time.
	c.deferredMu.Lock()
	c.deferredInboxItems[item.ItemID] = time.Now().Add(-time.Second)
	c.deferredMu.Unlock()
	owner.outcomeAfterProcess = true
	w, found, err = c.PlanScheduledBoardWork(ctx, pin.PrincipalID)
	if err != nil || !found {
		t.Fatal("claim did not become runnable")
	}
	if err = w.Run(ctx, make(chan struct{})); err != nil {
		t.Fatal(err)
	}
	if h.claimCalls != 2 || owner.acceptCalls != 1 || owner.processCalls != 2 || h.ackCalls != 1 || h.ackItemIDs[0] != item.ItemID {
		t.Fatal("retry did not reuse existing accepted turn and ACK only durable outcome")
	}
	if c.deferredInboxSnapshot()[item.ItemID].After(time.Now()) {
		t.Fatal("settled retry hint was retained")
	}
}

func TestBoardRetryHintDoesNotConcealReadyOrUnauthorizedWork(t *testing.T) {
	pin := boardInboxTestPin()
	h := newBoardInboxWireHarness(t, pin)
	deferred := boardInboxTestItem("fixture-deferred", "fixture-d-message", pin.CutoverAt.Add(time.Second), "synthetic")
	ready := boardInboxTestItem("fixture-ready", "fixture-r-message", pin.CutoverAt.Add(2*time.Second), "synthetic")
	ready.ThreadID = "fixture-other-thread"
	items := []boardcommunication.InboxItem{deferred, ready}
	h.inbox = func(int, string) boardcommunication.InboxPage { return boardcommunication.InboxPage{Items: items} }
	due := time.Now().Add(15 * time.Second)
	wait := map[string]time.Time{deferred.ItemID: due}
	scope := boardInboxTestScope(pin)
	filter := func(_ context.Context, i boardcommunication.InboxItem) (domaintask.Priority, bool, error) {
		return domaintask.PriorityNormal, true, nil
	}
	var hint agentheartbeat.Work
	i, _, found, err := nextScheduledBoardInboxItemAndRetryHint(context.Background(), h.client, scope, wait, filter, nil, false, &hint)
	if err != nil || !found || i.ItemID != ready.ItemID {
		t.Fatal("other thread was blocked by retry")
	}
	items = []boardcommunication.InboxItem{deferred}
	hint = agentheartbeat.Work{}
	_, _, found, err = nextScheduledBoardInboxItemAndRetryHint(context.Background(), h.client, scope, wait, filter, map[string]bool{deferred.ItemID: true}, false, &hint)
	if err != nil || found || !hint.PendingBoardRetryUntil.IsZero() {
		t.Fatal("structural failure manufactured a short wait")
	}
	_, _, found, err = nextScheduledBoardInboxItemAndRetryHint(context.Background(), h.client, scope, wait, func(context.Context, boardcommunication.InboxItem) (domaintask.Priority, bool, error) {
		return domaintask.PriorityHigh, false, nil
	}, nil, false, &hint)
	if err != nil || found || !hint.PendingBoardRetryUntil.IsZero() {
		t.Fatal("ineligible owner hint admitted")
	}
	items = []boardcommunication.InboxItem{}
	_, _, found, err = nextScheduledBoardInboxItemAndRetryHint(context.Background(), h.client, scope, wait, filter, nil, false, &hint)
	if err != nil || found || !hint.PendingBoardRetryUntil.IsZero() {
		t.Fatal("stale local defer manufactured pending work")
	}
	if h.claimCalls != 0 || h.ackCalls != 0 {
		t.Fatal("retry planning modified BOARD")
	}
}
