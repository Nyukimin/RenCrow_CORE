package main

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/boardcommunication"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentheartbeat"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/conversationruntime"
)

type boardBatchWireOwner struct {
	mu        sync.Mutex
	owner     string
	accepted  map[string]conversationruntime.ReadViewRequest
	outcome   map[string]bool
	calls     map[string]int
	a1, b, a2 string
	a1Started chan struct{}
	releaseA1 chan struct{}
}

func (o *boardBatchWireOwner) FindAcceptedBoardRequest(_ context.Context, s boardInboxSource) (conversationruntime.ReadViewRequest, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	req, ok := o.accepted[s.Binding.MessageID]
	return req, ok, nil
}
func (o *boardBatchWireOwner) AcceptBoardRequest(_ context.Context, s boardInboxSource) (conversationruntime.ReadViewRequest, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, ok := o.accepted[s.Binding.MessageID]; ok {
		return conversationruntime.ReadViewRequest{}, errors.New("duplicate accepted source")
	}
	req := boardInboxTestAcceptedRequest(s, o.owner)
	o.accepted[s.Binding.MessageID] = req
	return req, nil
}
func (o *boardBatchWireOwner) ProcessClaimedBoardRequest(ctx context.Context, _ conversationruntime.ReadViewRequest, s boardInboxSource, proof boardInboxClaim) (conversationruntime.TurnResult, error) {
	id := s.Binding.MessageID
	if proof.ClaimID == "" || proof.ClaimReceipt == "" {
		return conversationruntime.TurnResult{}, errors.New("missing actual claim handoff")
	}
	o.mu.Lock()
	o.calls[id]++
	if o.calls[id] != 1 {
		o.mu.Unlock()
		return conversationruntime.TurnResult{}, errors.New("duplicate generated outcome")
	}
	o.mu.Unlock()
	if id == o.a1 && o.a1Started != nil {
		close(o.a1Started)
		select {
		case <-ctx.Done():
			return conversationruntime.TurnResult{}, ctx.Err()
		case <-o.releaseA1:
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if id == o.a2 && !o.outcome[o.a1] {
		return conversationruntime.TurnResult{}, errors.New("same thread ran ahead of earlier result")
	}
	o.outcome[id] = true
	return conversationruntime.TurnResult{Status: conversationruntime.TurnStatusDelivered, Committed: true}, nil
}
func (o *boardBatchWireOwner) HasDurableBoardOutcome(_ context.Context, r conversationruntime.ReadViewRequest) (bool, error) {
	key, ok := r.Accepted.InputEvent.Payload["external_peer_binding"].(map[string]any)
	if !ok {
		return false, errors.New("missing canonical binding")
	}
	id, ok := key["message_id"].(string)
	if !ok {
		return false, errors.New("missing canonical message")
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.outcome[id], nil
}
func (o *boardBatchWireOwner) CorrelateTerminalBoardReply(context.Context, boardInboxSource) (bool, error) {
	return false, nil
}

func boardBatchAwait(t *testing.T, what string, condition func() bool) {
	t.Helper()
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", what)
}
func boardBatchWireFixture(t *testing.T, invalidHead bool) (*boardCommunicationComposition, *boardInboxWireHarness, *boardBatchWireOwner, []boardcommunication.InboxItem) {
	t.Helper()
	pin := boardInboxTestPin()
	pin.PrincipalID = "shiro"
	h := newBoardInboxWireHarness(t, pin)
	a1 := boardInboxTestItem("batch-a1", "message-a1", pin.CutoverAt.Add(time.Second), "synthetic A1")
	a2 := boardInboxTestItem("batch-a2", "message-a2", pin.CutoverAt.Add(2*time.Second), "synthetic A2")
	b := boardInboxTestItem("batch-b", "message-b", pin.CutoverAt.Add(3*time.Second), "synthetic B")
	a1.ThreadID = "thread-a"
	a2.ThreadID = a1.ThreadID
	b.ThreadID = "thread-b"
	a1.Recipients = []string{"shiro"}
	a2.Recipients = []string{"shiro"}
	b.Recipients = []string{"shiro"}
	items := []boardcommunication.InboxItem{a1, a2, b}
	h.threadByID[a1.ThreadID] = boardInboxTestThread(a1, "request", "")
	ta := h.threadByID[a1.ThreadID]
	ta.Thread.Participants = []string{"shiro", "peer-alpha"}
	a2msg := boardInboxTestThread(a2, "request", "").Thread.Messages[0]
	a2msg.Seq = 8
	ta.Thread.Messages = append(ta.Thread.Messages, a2msg)
	if invalidHead {
		ta.Thread.Participants = []string{"peer-alpha"}
	}
	h.threadByID[a1.ThreadID] = ta
	tb := boardInboxTestThread(b, "request", "")
	tb.Thread.Participants = []string{"shiro", "peer-alpha"}
	h.threadByID[b.ThreadID] = tb
	h.allowInboxItems(a1.ItemID, a2.ItemID, b.ItemID)
	h.claimResultByItem = map[string]boardcommunication.ClaimResult{}
	for _, i := range items {
		h.claimResultByItem[i.ItemID] = boardInboxClaimResult(i, "claimed")
	}
	h.inbox = func(_ int, cursor string) boardcommunication.InboxPage {
		if cursor != "" {
			return boardcommunication.InboxPage{}
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		var remaining []boardcommunication.InboxItem
		for _, i := range items {
			acked := false
			for _, id := range h.ackItemIDs {
				if id == i.ItemID {
					acked = true
				}
			}
			if !acked {
				remaining = append(remaining, i)
			}
		}
		return boardcommunication.InboxPage{Items: remaining}
	}
	scope := boardInboxTestScope(pin)
	scope.ResponderActorID = "shiro"
	o := &boardBatchWireOwner{owner: pin.OwnerID, accepted: map[string]conversationruntime.ReadViewRequest{}, outcome: map[string]bool{}, calls: map[string]int{}, a1: a1.MessageID, a2: a2.MessageID, b: b.MessageID}
	if !invalidHead {
		o.a1Started = make(chan struct{})
		o.releaseA1 = make(chan struct{})
	}
	c := &boardCommunicationComposition{deps: boardCommunicationCompositionDeps{Store: &boardCompositionStoreFake{pin: pin}, Client: h.client, Pin: pin, InboxScope: scope, ActorID: "shiro", Now: func() time.Time { return pin.CutoverAt.Add(time.Hour) }, AllowedChannelIDs: []string{"channel-alpha"}, AllowedPeerIDs: []string{"peer-alpha"}}, boardClient: h.client, peerOwner: o}
	return c, h, o, items
}
func startBoardBatchFixture(t *testing.T, c *boardCommunicationComposition) (*agentheartbeat.Scheduler, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	var s *agentheartbeat.Scheduler
	s = agentheartbeat.New([]string{"shiro"}, agentheartbeat.Sources{Board: func(ctx context.Context, actor string) (agentheartbeat.Work, bool, error) {
		return c.planThreadBatchWork(ctx, actor, boardThreadBatchPolicy{limit: 2, rescanInterval: 10 * time.Millisecond, canContinue: s.CanContinueBoardBatch})
	}}, nil)
	exited := make(chan struct{})
	go func() { defer close(exited); _ = s.Start(ctx) }()
	stop := func() {
		cancel()
		select {
		case <-exited:
		case <-time.After(2 * time.Second):
			t.Error("scheduler shutdown timed out")
		}
		wait, c := context.WithTimeout(context.Background(), 2*time.Second)
		defer c()
		if err := s.Wait(wait); err != nil {
			t.Errorf("reservation failed to drain: %v", err)
		}
	}
	return s, stop
}

func TestBoardThreadBatchActualSchedulerWireIndependentAndOrdered(t *testing.T) {
	c, h, o, items := boardBatchWireFixture(t, false)
	_, stop := startBoardBatchFixture(t, c)
	defer stop()
	var release sync.Once
	defer release.Do(func() { close(o.releaseA1) })
	select {
	case <-o.a1Started:
	case <-time.After(2 * time.Second):
		t.Fatal("A1 did not start through canonical claim")
	}
	// B must complete its genuine wire ACK while A1 is deliberately waiting.
	boardBatchAwait(t, "B durably processed and ACKed before release A1", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return len(h.ackItemIDs) == 1 && h.ackItemIDs[0] == items[2].ItemID
	})
	h.mu.Lock()
	claimsBefore := append([]string(nil), h.claimItemIDs...)
	h.mu.Unlock()
	for _, id := range claimsBefore {
		if id == items[1].ItemID {
			t.Fatal("A2 claimed before A1 completed")
		}
	}
	o.mu.Lock()
	a1Done := o.outcome[o.a1]
	a2Started := o.calls[o.a2]
	o.mu.Unlock()
	if a1Done || a2Started != 0 {
		t.Fatal("A1/A2 ordering violation")
	}
	release.Do(func() { close(o.releaseA1) })
	boardBatchAwait(t, "A1 then A2 ACKed", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.ackCalls == 3 })
	h.mu.Lock()
	acks := append([]string(nil), h.ackItemIDs...)
	claims := append([]string(nil), h.claimItemIDs...)
	h.mu.Unlock()
	if !reflect.DeepEqual(acks, []string{items[2].ItemID, items[0].ItemID, items[1].ItemID}) || len(claims) != 3 {
		t.Fatalf("ACK order / exact claim count wrong: %v / %v", acks, claims)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, i := range items {
		if o.calls[i.MessageID] != 1 || !o.outcome[i.MessageID] {
			t.Fatal("duplicate or missing committed result")
		}
	}
}

func TestBoardThreadBatchActualSchedulerCanonicalMismatchDoesNotBlockOtherLane(t *testing.T) {
	c, h, o, items := boardBatchWireFixture(t, true)
	_, stop := startBoardBatchFixture(t, c)
	defer stop()
	boardBatchAwait(t, "valid B ACK and structural retry retained", func() bool {
		h.mu.Lock()
		acked := len(h.ackItemIDs) == 1 && h.ackItemIDs[0] == items[2].ItemID
		h.mu.Unlock()
		if !acked {
			return false
		}
		due, structural, _ := c.boardInboxSelectionSnapshot()
		return structural[items[0].ItemID] && due[items[0].ItemID].After(time.Now())
	})
	h.mu.Lock()
	claims := append([]string(nil), h.claimItemIDs...)
	h.mu.Unlock()
	if !reflect.DeepEqual(claims, []string{items[2].ItemID}) {
		t.Fatalf("canonical error or same-thread successor falsely claimed: %v", claims)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.calls[items[0].MessageID] != 0 || o.calls[items[1].MessageID] != 0 || o.calls[items[2].MessageID] != 1 {
		t.Fatal("retry lane crossed canonical boundary")
	}
}

func TestBoardThreadBatchArrivalAfterFirstIndependentCompletion(t *testing.T) {
	c, h, o, items := boardBatchWireFixture(t, false)
	incoming := boardInboxTestItem("batch-c", "message-c", items[2].CreatedAt.Add(time.Second), "synthetic late C")
	incoming.ThreadID = "thread-c"
	incoming.Recipients = []string{"shiro"}
	tc := boardInboxTestThread(incoming, "request", "")
	tc.Thread.Participants = []string{"shiro", "peer-alpha"}
	h.threadByID[incoming.ThreadID] = tc
	h.claimResultByItem[incoming.ItemID] = boardInboxClaimResult(incoming, "claimed")
	h.allowInboxItems(items[0].ItemID, items[1].ItemID, items[2].ItemID, incoming.ItemID)
	var visible atomic.Bool
	old := h.inbox
	h.inbox = func(read int, cursor string) boardcommunication.InboxPage {
		p := old(read, cursor)
		if cursor == "" && visible.Load() {
			h.mu.Lock()
			defer h.mu.Unlock()
			for _, id := range h.ackItemIDs {
				if id == incoming.ItemID {
					return p
				}
			}
			p.Items = append(p.Items, incoming)
		}
		return p
	}
	_, stop := startBoardBatchFixture(t, c)
	defer stop()
	var release sync.Once
	defer release.Do(func() { close(o.releaseA1) })
	select {
	case <-o.a1Started:
	case <-time.After(2 * time.Second):
		t.Fatal("A1 start timeout")
	}
	boardBatchAwait(t, "B complete", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.ackCalls == 1 && h.ackItemIDs[0] == items[2].ItemID
	})
	// Deliberately wait until the original batch has no eligible refill before
	// exposing another thread; the free lane must not wait for A1.
	time.Sleep(30 * time.Millisecond)
	visible.Store(true)
	boardBatchAwait(t, "late C completes while A1 remains waiting", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.ackCalls == 2 && h.ackItemIDs[1] == incoming.ItemID
	})
	o.mu.Lock()
	early := o.outcome[o.a1] || o.calls[o.a2] != 0
	o.mu.Unlock()
	if early {
		t.Fatal("same-thread predecessor lost")
	}
	release.Do(func() { close(o.releaseA1) })
	boardBatchAwait(t, "A1 then A2 complete", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return h.ackCalls == 4 })
	h.mu.Lock()
	defer h.mu.Unlock()
	if !reflect.DeepEqual(h.ackItemIDs, []string{items[2].ItemID, incoming.ItemID, items[0].ItemID, items[1].ItemID}) || h.claimCalls != 4 {
		t.Fatal("late arrival / same thread order or duplicate delivery")
	}
}

func TestBoardThreadBatchAmbiguousInboxTimestampDoesNotInventThreadSequence(t *testing.T) {
	c, h, _, items := boardBatchWireFixture(t, false)
	items[1].CreatedAt = items[0].CreatedAt // Inbox has no canonical sequence
	h.inbox = func(_ int, _ string) boardcommunication.InboxPage { return boardcommunication.InboxPage{Items: items} }
	got, err := c.threadBatchHeads(context.Background(), "shiro")
	if err != nil || len(got) != 1 || got[0].item.ItemID != items[2].ItemID {
		t.Fatalf("ambiguous lane should stay pending while independent thread is eligible: %v %v", len(got), err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.threadReads != 0 || h.claimCalls != 0 || h.ackCalls != 0 {
		t.Fatal("discovery attempted body-read/claim/ACK")
	}
}
