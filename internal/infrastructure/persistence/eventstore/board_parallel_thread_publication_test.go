package eventstore

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/conversationruntime"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

// Actual on-disk SQLite, synthetic canonical external messages only. The
// same responder/principal must not cross thread session, outcome, or exact
// publication lease when separate generations complete concurrently.
func TestBoardParallelThreadsActualSQLiteExactPublicationLease(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	store, err := NewSQLiteStore(filepath.Join(t.TempDir(), "parallel-board.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const journal = "journal_0123456789abcdef0123456789abcdef"
	const actor = "shiro"
	makeInput := func(label string) AcceptInput {
		in := externalPeerAcceptInput(modulecore.NewSessionID(), "board-message-"+label, "synthetic thread "+label)
		in.OperationID = "parallel-operation-" + label
		in.ClientSubmissionID = "parallel-submission-" + label
		in.ExternalPeerBinding.BoardInstanceID = journal
		in.ExternalPeerBinding.ThreadID = "thread-" + label
		in.ExternalPeerBinding.ResponderActorID = actor
		in.ExternalPeerBinding.RecipientPrincipalID = actor
		sourceActorID := "board:" + journal + ":" + in.ExternalPeerBinding.SenderPrincipalID
		in.ActorID = sourceActorID
		in.InputEvent.Payload["source_actor_id"] = sourceActorID
		in.InputEvent.Payload["to"] = actor
		in.InputMessage.ToActor = actor
		in.InputMessage.FromActor = sourceActorID
		in.InputEvent.Payload["external_peer_binding"] = externalPeerBindingPayload(*in.ExternalPeerBinding)
		return in
	}
	a, b := makeInput("a"), makeInput("b")
	type acceptedResult struct {
		i     int
		value AcceptedTurn
		err   error
	}
	ready := make(chan acceptedResult, 2)
	for i, in := range []AcceptInput{a, b} {
		go func(i int, in AcceptInput) { v, e := store.AcceptTurn(ctx, in); ready <- acceptedResult{i, v, e} }(i, in)
	}
	accepted := make([]AcceptedTurn, 2)
	for range accepted {
		r := <-ready
		if r.err != nil {
			t.Fatal(r.err)
		}
		accepted[r.i] = r.value
	}
	if accepted[0].SessionID == accepted[1].SessionID || accepted[0].TurnID == accepted[1].TurnID {
		t.Fatal("merged independent thread sessions")
	}
	pin := BoardConnectionPin{OwnerID: a.OwnerID, JournalInstanceID: journal, PrincipalID: actor, CutoverAt: accepted[0].InputEvent.OccurredAt.UTC()}
	if accepted[1].InputEvent.OccurredAt.Before(pin.CutoverAt) {
		pin.CutoverAt = accepted[1].InputEvent.OccurredAt.UTC()
	}
	if _, err := store.PinBoardConnectionForPrincipal(ctx, pin); err != nil {
		t.Fatal(err)
	}
	lookA, ba := externalPublicationCommitFixture(t, a, accepted[0])
	lookB, bb := externalPublicationCommitFixture(t, b, accepted[1])
	type commitResult struct {
		i     int
		value conversationruntime.ExternalCommittedBundle
		err   error
	}
	committedCh := make(chan commitResult, 2)
	for i, bundle := range []conversationruntime.ExternalCommitBundle{ba, bb} {
		go func(i int, bundle conversationruntime.ExternalCommitBundle) {
			v, e := store.CommitExternalTurnBundle(ctx, bundle)
			committedCh <- commitResult{i, v, e}
		}(i, bundle)
	}
	commits := make([]conversationruntime.ExternalCommittedBundle, 2)
	for range commits {
		r := <-committedCh
		if r.err != nil {
			t.Fatal(r.err)
		}
		commits[r.i] = r.value
	}
	for i, lk := range []conversationruntime.ExternalTurnLookup{lookA, lookB} {
		read, found, err := store.LoadExternalCommittedOutcome(ctx, lk)
		if err != nil || !found || read.Lookup != lk || read.PublicationIntent.CanonicalResponseMessageID != commits[i].PublicationIntent.CanonicalResponseMessageID {
			t.Fatal("outcome did not retain exact thread scope")
		}
	}
	scope := BoardPublicationScope{OwnerID: pin.OwnerID, JournalInstanceID: pin.JournalInstanceID, PrincipalID: actor}
	now := pin.CutoverAt.Add(5 * time.Minute)
	type claimResult struct {
		i         int
		lease     BoardPublicationLease
		available bool
		err       error
	}
	claimCh := make(chan claimResult, 2)
	for i, bundle := range commits {
		in := BoardPublicationClaimInput{Scope: scope, ResponderActorID: actor, CanonicalResponseMessageID: bundle.PublicationIntent.CanonicalResponseMessageID, Now: now, LeaseDuration: time.Minute}
		go func(i int, in BoardPublicationClaimInput) {
			v, ok, e := store.ClaimBoardPublication(ctx, in)
			claimCh <- claimResult{i, v, ok, e}
		}(i, in)
	}
	leases := make([]BoardPublicationLease, 2)
	for range leases {
		r := <-claimCh
		if r.err != nil || !r.available {
			t.Fatalf("independent exact publication lease: %t %v", r.available, r.err)
		}
		leases[r.i] = r.lease
	}
	if leases[0].WorkID == leases[1].WorkID || leases[0].LeaseToken == leases[1].LeaseToken {
		t.Fatal("shared work or token between threads")
	}
	for i, l := range leases {
		if l.PublicationIntent.Target.ThreadID != []string{"thread-a", "thread-b"}[i] || l.PublicationIntent.CanonicalResponseMessageID != commits[i].PublicationIntent.CanonicalResponseMessageID {
			t.Fatal("got other thread publication")
		}
		_, available, err := store.ClaimBoardPublication(ctx, BoardPublicationClaimInput{Scope: scope, ResponderActorID: actor, CanonicalResponseMessageID: l.PublicationIntent.CanonicalResponseMessageID, Now: now, LeaseDuration: time.Minute})
		if err != nil || available {
			t.Fatalf("existing thread lease was not exclusive: %t %v", available, err)
		}
	}
}
