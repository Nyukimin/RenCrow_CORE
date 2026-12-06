package taskmeeting

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/worldread"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskmanager"
	domaintask "github.com/Nyukimin/RenCrow_CORE/internal/domain/task"
	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/eventstore"
	taskpersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/task"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestWorldPresenceOwnerGathersBeforeSnapshotAndRecoversImmutableCommands(t *testing.T) {
	exerciseGatherRecovery(t, false)
}

func TestExpiredGatherSettlesOnlyAfterMatchingRejectedReceipt(t *testing.T) {
	exerciseGatherRecovery(t, true)
}

func TestBookClubWorldGatherUsesOnlyItsFourParticipants(t *testing.T) {
	exerciseGatherRecoveryRoster(t, false, true, false)
}

func TestWorldGatherRecoversSwappedMeetingSeats(t *testing.T) {
	exerciseGatherRecoveryRoster(t, false, false, true)
}

func exerciseGatherRecovery(t *testing.T, rejectedStart bool) {
	exerciseGatherRecoveryRoster(t, rejectedStart, false, false)
}

func exerciseGatherRecoveryRoster(t *testing.T, rejectedStart, bookClub, swappedSeats bool) {
	t.Helper()
	ctx := context.Background()
	var snapshotCalls atomic.Int32
	declaration, declaredAudience, declaredBindings := worldPresenceTestDeclaration()
	audience, bindings := declaredAudience, declaredBindings
	coordinatorActorID := declaration.CoordinatorActorID
	rosterID := domaintask.TaskMeetingRosterID("")
	topic := ""
	var bookDiscussion *domaintask.TaskMeetingBookDiscussion
	if bookClub {
		rosterID = domaintask.TaskMeetingRosterBookClub4
		topic = "注文の多い料理店"
		coordinatorActorID = "shiro"
		audience = domaintask.TaskMeetingBookClubAudienceFor(coordinatorActorID)
		bindings = make([]domainmeeting.WorldActorBinding, 0, len(audience))
		declaredByCore := make(map[string]domainmeeting.WorldActorBinding, len(declaredBindings))
		for _, binding := range declaredBindings {
			declaredByCore[binding.CoreActorID] = binding
		}
		for _, actorID := range audience {
			bindings = append(bindings, declaredByCore[actorID])
		}
		bookDiscussion = &domaintask.TaskMeetingBookDiscussion{BookTitle: topic, BoardThreadID: "thread_book_001",
			BoardChannelID: "channel_books", FacilitatorID: coordinatorActorID}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		snapshotCalls.Add(1)
		actors := make(map[string]any, len(bindings))
		for _, binding := range bindings {
			actors[binding.WorldActorID] = map[string]any{"room_id": declaration.Rooms.Living}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"schema_version": 1, "world_id": declaration.WorldID, "timeline_id": declaration.TimelineID,
			"timeline_epoch": declaration.TimelineEpoch, "state_seq": 7, "state_hash": strings.Repeat("a", 64),
			"state": map[string]any{"actors": actors, "activities": map[string]any{}, "resources": map[string]any{}, "reservations": []any{}}})
	}))
	defer server.Close()
	declaration.WorldBaseURL = server.URL
	frozenDeclaration, _, err := domainmeeting.CanonicalTaskMeetingDeclarationJSON(declaration)
	if err != nil {
		t.Fatal(err)
	}
	eventStorePath := filepath.Join(t.TempDir(), "meeting.sqlite")
	eventStore, err := eventstore.NewSQLiteStore(eventStorePath)
	if err != nil {
		t.Fatal(err)
	}
	defer eventStore.Close()
	taskRoot, err := os.MkdirTemp(".", ".taskmeeting-world-presence-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(taskRoot) })
	taskStore, err := taskpersistence.NewJSONLStore(taskRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer taskStore.Close()
	manager := taskmanager.New(taskStore, taskmanager.DefaultParallelLimits())
	registration, err := eventStore.EnsureTaskMeetingScheduleRegistration(ctx, eventstore.TaskMeetingRegistrationRequest{Declaration: declaration, FrozenDeclaration: frozenDeclaration},
		func(context.Context, domainmeeting.TaskMeetingDeclaration) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	key := domainmeeting.OccurrenceKey{ScheduleID: registration.ScheduleID, LocalDate: "2026-11-18", Slot: "08:00", Timezone: domainmeeting.TimezoneJST}
	if bookClub {
		key.RequestID = "123e4567-e89b-42d3-a456-426614174000"
	}
	canonicalConfig, configSHA, err := domainmeeting.CanonicalTaskMeetingDeclarationJSON(declaration)
	if err != nil {
		t.Fatal(err)
	}
	frozenInput := []byte(`{"operation":"taskmeeting.root"}`)
	inputHash := sha256.Sum256(frozenInput)
	rootRequest := domaintask.TaskMeetingInvocationRequest{OccurrenceKey: key.String(), Purpose: domaintask.TaskMeetingPurposeRoot,
		RosterID: rosterID, BookDiscussion: bookDiscussion,
		CoordinatorActorID: coordinatorActorID, ActorID: coordinatorActorID, ConfiguredOwnerUserID: registration.OwnerUserID,
		ConfigRevision: registration.Revision, RegistrationEvidenceID: registration.RegistrationEvidenceID, FrozenConfig: canonicalConfig,
		Audience: append([]string(nil), audience...), FrozenInput: frozenInput, Timing: declaration.Timing}
	stateAuth := func(context.Context, domaintask.Task, domaintask.Run, domaintask.SharedRoleContext) error { return nil }
	root, rootRun, rootProof, err := manager.EnsureTaskMeetingRootInvocation(ctx, rootRequest,
		func(context.Context, domaintask.TaskMeetingInvocationRequest, domaintask.Task, domaintask.Run, domaintask.SharedRoleContext) error {
			return nil
		}, func(context.Context) error { return nil }, stateAuth)
	if err != nil {
		t.Fatal(err)
	}
	_, err = eventStore.PinTaskMeetingOccurrenceRegistration(ctx, registration, key, func(context.Context, eventstore.TaskMeetingScheduleRegistrationReceipt, domainmeeting.OccurrenceKey) error {
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	groupRequest := eventstore.TaskMeetingGroupSessionRequest{OccurrenceKey: key.String(), TaskID: root.TaskID, RunID: rootRun.RunID, OwnerUserID: registration.OwnerUserID,
		CoordinatorActorID: coordinatorActorID, RegistrationEvidenceID: registration.RegistrationEvidenceID, ConfigRevision: registration.Revision,
		ConfigSHA256: configSHA, InputSHA256: hex.EncodeToString(inputHash[:]), RequestID: "meeting-session:" + key.String(), Audience: append([]string(nil), audience...)}
	session, err := eventStore.EnsureTaskMeetingGroupSession(ctx, groupRequest, taskStore, stateAuth, domaintask.TaskMeetingStateAuthorizationCheck(stateAuth))
	if err != nil {
		t.Fatal(err)
	}
	config := domainmeeting.ConfigSnapshot{ScheduleID: registration.ScheduleID, Revision: registration.Revision, Timing: declaration.Timing,
		WorldBaseURL: declaration.WorldBaseURL, WorldCredentialEnv: declaration.WorldCredentialEnv, WorldID: declaration.WorldID, TimelineID: declaration.TimelineID, TimelineEpoch: declaration.TimelineEpoch,
		Topic: topic, RosterID: rosterID, BookDiscussion: bookDiscussion,
		CoordinatorActorID: coordinatorActorID, ConfiguredActors: append([]string(nil), audience...), WorldActorBindings: append([]domainmeeting.WorldActorBinding(nil), bindings...), RegisteredActors: append([]string(nil), audience...),
		RegistrationEvidenceID: registration.RegistrationEvidenceID, Rooms: declaration.Rooms, MeetingDeadlineAfterSecs: declaration.MeetingDeadlineAfterSecs}
	meeting, err := domainmeeting.NewOccurrence(config, key)
	if err != nil {
		t.Fatal(err)
	}
	meeting, err = meeting.BindNativeExecution(meeting.Guard(), root.TaskID, rootRun.RunID, rootProof.AdmissionEvidenceID)
	if err != nil {
		t.Fatal(err)
	}
	now := meeting.ScheduledAt.Add(time.Minute)
	meeting, err = meeting.BeginGathering(meeting.Guard(), now)
	if err != nil {
		t.Fatalf("begin gathering: %v", err)
	}
	actorIDs := make([]string, 0, len(declaredBindings))
	for _, binding := range declaredBindings {
		actorIDs = append(actorIDs, binding.WorldActorID)
	}
	client, err := worldread.New(worldread.Config{BaseURL: server.URL, Credential: "private-world-token", WorldID: declaration.WorldID, TimelineID: declaration.TimelineID, TimelineEpoch: declaration.TimelineEpoch, ActorIDs: actorIDs})
	if err != nil {
		t.Fatal(err)
	}
	fakeGather := newTaskMeetingGatherWorldFixture(declaration, declaredBindings, meeting.WorldSeatAssignments, func() time.Time { return now })
	fakeGather.loseStartActor = bindings[1].WorldActorID
	if swappedSeats {
		// Swap a pair in both the resident and coder formations.
		for _, pair := range [][2]int{{0, 1}, {4, 5}} {
			first, second := bindings[pair[0]], bindings[pair[1]]
			firstActor, secondActor := fakeGather.actors[first.WorldActorID], fakeGather.actors[second.WorldActorID]
			for _, assignment := range meeting.WorldSeatAssignments {
				switch assignment.ActorID {
				case first.CoreActorID:
					secondActor.SlotID = assignment.SlotID
				case second.CoreActorID:
					firstActor.SlotID = assignment.SlotID
				}
			}
			firstActor.RoomID, secondActor.RoomID = declaration.Rooms.Living, declaration.Rooms.Living
			fakeGather.actors[first.WorldActorID], fakeGather.actors[second.WorldActorID] = firstActor, secondActor
		}
	}
	owner := WorldPresenceOwner{SnapshotReader: client, GatherRequired: true,
		GatherClientFactory: func() (TaskMeetingWorldGatherClient, error) { return fakeGather, nil },
		EventStore:          eventStore, TaskReader: taskStore, AuthorizeRead: stateAuth, CredentialEnv: declaration.WorldCredentialEnv,
		AuthorizeGather: func(context.Context, domaintask.Task, domaintask.Run, domaintask.SharedRoleContext, domainmeeting.WorldGatherCommandIntent) error {
			return nil
		},
		AuthorizeObserve: func(context.Context, domaintask.Task, domaintask.Run, domaintask.SharedRoleContext, domainmeeting.WorldObservationRequest) error {
			return nil
		},
		Now: func() time.Time { return now }}
	settlementScope := domainmeeting.WorldObservationRequest{Key: key, TaskID: root.TaskID, RunID: rootRun.RunID,
		ConfigRevision: registration.Revision, ConfigSHA256: configSHA, OwnerUserID: registration.OwnerUserID,
		RegistrationEvidenceID: registration.RegistrationEvidenceID, CoordinatorActorID: coordinatorActorID,
		Session: session.SessionID, Thread: session.ThreadID, Generation: meeting.Generation, Epoch: meeting.Epoch,
		Audience: append([]string(nil), audience...), ActorBindings: append([]domainmeeting.WorldActorBinding(nil), bindings...),
		SeatAssignments: append([]domainmeeting.WorldSeatAssignment(nil), meeting.WorldSeatAssignments...), Rooms: declaration.Rooms}
	neverStarted := owner
	neverStarted.GatherClientFactory, neverStarted.AuthorizeGather = nil, nil
	if err := neverStarted.SettlePendingGather(ctx, settlementScope, declaration); err != nil || snapshotCalls.Load() != 0 {
		t.Fatalf("settle terminal occurrence with no owned move/credentials: err=%v source_snapshots=%d", err, snapshotCalls.Load())
	}
	firstMember := worldGatherActor{coreID: bindings[0].CoreActorID, worldID: bindings[0].WorldActorID, target: declaration.Rooms.Living}
	unknownStart, err := gatherIntent(settlementScope, firstMember, domainmeeting.WorldGatherPhaseStart, domainmeeting.WorldGatherCommandReceipt{})
	if err != nil {
		t.Fatal(err)
	}
	if _, created, err := eventStore.PrepareTaskMeetingWorldGather(ctx, unknownStart, taskStore, stateAuth,
		func(context.Context, domaintask.Task, domaintask.Run, domaintask.SharedRoleContext, domainmeeting.WorldGatherCommandIntent) error {
			return nil
		}); err != nil || !created {
		t.Fatalf("prepare unknown start fixture: created=%t err=%v", created, err)
	}
	terminalUnknown := owner
	terminalUnknown.Now = func() time.Time { return meeting.DeadlineAt.Add(time.Second) }
	terminalUnknown.GatherClientFactory, terminalUnknown.AuthorizeGather = nil, nil
	if err := terminalUnknown.SettlePendingGather(ctx, settlementScope, declaration); !errors.Is(err, domainmeeting.ErrNotReady) {
		t.Fatalf("terminal unknown start reconciliation = %v, want pending safe unknown", err)
	}
	if got := fakeGather.commandAttemptsForActor(worldread.HomeActionMove, bindings[0].WorldActorID); got != 0 {
		t.Fatalf("terminal cleanup dispatched an unknown/new move: command attempts=%d", got)
	}
	if rejectedStart {
		if err := owner.SettlePendingGather(ctx, settlementScope, declaration); !errors.Is(err, domainmeeting.ErrNotReady) {
			t.Fatalf("missing receipt: %v", err)
		}
		fakeGather.commands[unknownStart.StableKey] = worldread.CommandResult{Receipt: worldread.CommandReceipt{ReceiptID: "rcp_kuro", Status: "rejected", Reason: "resource_conflict"}, Duplicate: true}
		if err := owner.SettlePendingGather(ctx, settlementScope, declaration); err != nil {
			t.Fatal(err)
		}
		_, outcome, found, err := eventStore.FindTaskMeetingWorldGather(ctx, unknownStart, taskStore, stateAuth)
		if err != nil || !found || outcome.RejectionReason != "resource_conflict" || outcome.Receipt.ReceiptID != "rcp_kuro" {
			t.Fatalf("missing rejection: %+v, %v", outcome, err)
		}
		if err := neverStarted.SettlePendingGather(ctx, settlementScope, declaration); err != nil {
			t.Fatalf("persisted rejection: %v", err)
		}
		if len(fakeGather.commandAttempts) != 0 {
			t.Fatal("settlement issued a movement command")
		}
		actor := fakeGather.actors[firstMember.worldID]
		// No retry until WORLD advances past the rejected snapshot.
		if err := reconcileGatherActor(ctx, &owner, fakeGather, unknownStart, actor, 0, true); !errors.Is(err, domainmeeting.ErrNotReady) || len(fakeGather.commandAttempts) != 0 {
			t.Fatalf("unchanged WORLD state retried: %v", err)
		}
		if err := reconcileGatherActor(ctx, &owner, fakeGather, unknownStart, actor, 1, true); !errors.Is(err, domainmeeting.ErrNotReady) {
			t.Fatalf("bounded retry: %v", err)
		}
		if fakeGather.commandAttemptsForActor(worldread.HomeActionMove, firstMember.worldID) != 1 {
			t.Fatal("expected exactly one new move attempt")
		}
		now = now.Add(2 * time.Minute)
		if err := owner.SettlePendingGather(ctx, settlementScope, declaration); err != nil {
			t.Fatalf("settle committed successor after expiration: %v", err)
		}
		if err := neverStarted.SettlePendingGather(ctx, settlementScope, declaration); err != nil {
			t.Fatalf("recover completed successor: %v", err)
		}
		return
	}
	requestID := key.String() + "|gather"
	if _, _, err := owner.GatherAndRead(ctx, meeting, requestID, session.ThreadID); !errors.Is(err, errWorldGatherResponseLost) {
		t.Fatalf("lost move-start response = %v, want injected response loss after effect", err)
	}
	if snapshotCalls.Load() != 0 {
		t.Fatalf("intermediate absent/in-transit snapshot was cached: calls=%d", snapshotCalls.Load())
	}
	if err := eventStore.Close(); err != nil {
		t.Fatal(err)
	}
	eventStore, err = eventstore.NewSQLiteStore(eventStorePath)
	if err != nil {
		t.Fatalf("reopen gather journal after lost start response: %v", err)
	}
	defer eventStore.Close()
	owner.EventStore = eventStore
	if _, _, err := owner.GatherAndRead(ctx, meeting, requestID, session.ThreadID); !errors.Is(err, domainmeeting.ErrNotReady) {
		t.Fatalf("reconcile move start and prepare %d actors: %v, want not-ready pending due", len(audience), err)
	}
	if swappedSeats {
		if fakeGather.actionCount(worldread.HomeActionMove) != 4 {
			t.Fatalf("swapped seat recovery started meeting moves before unseating: starts=%d", fakeGather.actionCount(worldread.HomeActionMove))
		}
		for _, payload := range fakeGather.movePayloads[:4] {
			if payload.SlotID != "" {
				t.Fatalf("swap staging retained occupied seat %q", payload.SlotID)
			}
		}
		now = now.Add(2 * time.Minute)
		if _, _, err := owner.GatherAndRead(ctx, meeting, requestID, session.ThreadID); !errors.Is(err, domainmeeting.ErrNotReady) {
			t.Fatalf("finish swap staging and start assigned seats: %v", err)
		}
		if fakeGather.actionCount(worldread.HomeActionMove) <= 4 {
			t.Fatalf("assigned moves did not start after swap staging: starts=%d", fakeGather.actionCount(worldread.HomeActionMove))
		}
		for _, payload := range fakeGather.movePayloads[4:] {
			if payload.SlotID == "" || !domainmeeting.IsWorldMeetingSeatID(payload.SlotID) {
				t.Fatalf("post-staging move did not use an assigned meeting slot: %+v", payload)
			}
		}
	} else if fakeGather.actionCount(worldread.HomeActionMove) != len(audience) {
		t.Fatalf("stable start replays/new actor starts = %d, want exactly %d start operations", fakeGather.actionCount(worldread.HomeActionMove), len(audience))
	}
	if swappedSeats {
		now = now.Add(time.Minute)
	} else {
		now = meeting.ScheduledAt.Add(3 * time.Minute)
	}
	fakeGather.loseFinishActor = bindings[0].WorldActorID
	if _, _, err := owner.GatherAndRead(ctx, meeting, requestID, session.ThreadID); !errors.Is(err, errWorldGatherResponseLost) {
		t.Fatalf("lost finish response = %v, want injected response loss after effect", err)
	}
	if err := eventStore.Close(); err != nil {
		t.Fatal(err)
	}
	eventStore, err = eventstore.NewSQLiteStore(eventStorePath)
	if err != nil {
		t.Fatalf("reopen gather journal after lost finish response: %v", err)
	}
	defer eventStore.Close()
	owner.EventStore = eventStore
	firstActor := bindings[0].WorldActorID
	arrivedState := fakeGather.actors[firstActor]
	fakeGather.replaceActorWithForeignMove(firstActor, declaration.Rooms.Living)
	finishCalls := fakeGather.commandAttemptsForActor(worldread.HomeActionFinish, firstActor)
	if _, _, err := owner.GatherAndRead(ctx, meeting, requestID, session.ThreadID); !errors.Is(err, domainmeeting.ErrNotReady) {
		t.Fatalf("replacement activity reconciliation = %v, want not-ready", err)
	}
	if got := fakeGather.commandAttemptsForActor(worldread.HomeActionFinish, firstActor); got != finishCalls {
		t.Fatalf("foreign replacement activity was finished: finish calls=%d before=%d", got, finishCalls)
	}
	fakeGather.actors[firstActor] = arrivedState
	if swappedSeats {
		now = now.Add(2 * time.Minute) // A later assigned move may start while the earlier finish is recovered.
	}
	first, firstPresence, err := owner.GatherAndRead(ctx, meeting, requestID, session.ThreadID)
	if err != nil {
		t.Fatalf("replay exact finish key and record final snapshot: %v actors=%+v now=%s", err, fakeGather.actors, now.Format(time.RFC3339Nano))
	}
	if snapshotCalls.Load() != 0 || len(firstPresence) != len(audience) || first.EvidenceID.Validate() != nil {
		t.Fatalf("final observation calls=%d evidence=%+v presence=%d", snapshotCalls.Load(), first, len(firstPresence))
	}
	if !sameWorldStrings(first.Audience, audience) {
		t.Fatalf("persisted World scope audience=%v, want exact occurrence audience %v", first.Audience, audience)
	}
	seenPresence := make(map[string]struct{}, len(firstPresence))
	for index, evidence := range firstPresence {
		if evidence.RoomRef != declaration.Rooms.Living || !containsCoreActor(audience, evidence.ActorID) {
			t.Fatalf("actor index %d evidence=%+v is outside the occurrence audience or shared room", index, evidence)
		}
		if _, duplicate := seenPresence[evidence.ActorID]; duplicate {
			t.Fatalf("duplicate presence proof for actor %q", evidence.ActorID)
		}
		seenPresence[evidence.ActorID] = struct{}{}
	}
	for _, actorID := range audience {
		if _, found := seenPresence[actorID]; !found {
			t.Fatalf("persisted presence proof omitted occurrence actor %q", actorID)
		}
	}
	for _, binding := range bindings {
		actor := fakeGather.actors[binding.WorldActorID]
		if want := meetingSlotForActor(settlementScope, binding.CoreActorID); actor.SlotID != want {
			t.Fatalf("actor %q final slot=%q want occurrence meeting slot %q", binding.WorldActorID, actor.SlotID, want)
		}
	}
	second, secondPresence, err := owner.GatherAndRead(ctx, meeting, requestID, session.ThreadID)
	if err != nil {
		t.Fatalf("recover saved World observation receipt: %v", err)
	}
	if snapshotCalls.Load() != 0 || second.EvidenceID != first.EvidenceID || second.Snapshot.OwnerProofID != first.Snapshot.OwnerProofID || len(secondPresence) != len(audience) || secondPresence[0].EvidenceID != firstPresence[0].EvidenceID {
		t.Fatalf("receipt replay called WORLD or changed evidence: calls=%d first=%+v second=%+v", snapshotCalls.Load(), first, second)
	}
	finishedState := fakeGather.actors[firstActor]
	fakeGather.replaceActorWithForeignMove(firstActor, declaration.Rooms.Living)
	completedWithoutCredentials := owner
	completedWithoutCredentials.GatherClientFactory, completedWithoutCredentials.AuthorizeGather = nil, nil
	finishAttempts := fakeGather.commandAttemptsForActor(worldread.HomeActionFinish, firstActor)
	if err := completedWithoutCredentials.SettlePendingGather(ctx, settlementScope, declaration); err != nil {
		t.Fatalf("terminal cleanup after all owned finishes: %v", err)
	}
	if got := fakeGather.commandAttemptsForActor(worldread.HomeActionFinish, firstActor); got != finishAttempts {
		t.Fatalf("terminal cleanup touched replacement activity: finish attempts=%d before=%d", got, finishAttempts)
	}
	fakeGather.actors[firstActor] = finishedState
	refresh, refreshPresence, err := owner.GatherAndRead(ctx, meeting, requestID+"|refresh", session.ThreadID)
	if err != nil || refresh.EvidenceID == first.EvidenceID || len(refreshPresence) != len(audience) || snapshotCalls.Load() != 0 {
		t.Fatalf("read-only post-gather refresh: evidence=%+v presence=%d source_snapshots=%d err=%v", refresh, len(refreshPresence), snapshotCalls.Load(), err)
	}
	if bookClub {
		for _, binding := range declaredBindings {
			if containsCoreActor(audience, binding.CoreActorID) {
				continue
			}
			if fakeGather.commandAttemptsForActor(worldread.HomeActionMove, binding.WorldActorID) != 0 || fakeGather.actors[binding.WorldActorID].RoomID != "outside-meeting-venue" {
				t.Fatalf("nonparticipant %q was gathered: moves=%d actor=%+v", binding.CoreActorID,
					fakeGather.commandAttemptsForActor(worldread.HomeActionMove, binding.WorldActorID), fakeGather.actors[binding.WorldActorID])
			}
		}
	}
	changed := meeting
	changed.WorldID = "retargeted"
	if _, _, err := owner.GatherAndRead(ctx, changed, requestID, session.ThreadID); err == nil {
		t.Fatal("retargeted World config accepted")
	}
	if snapshotCalls.Load() != 0 {
		t.Fatalf("retargeted config reached WORLD: calls=%d", snapshotCalls.Load())
	}
}

func containsCoreActor(audience []string, actorID string) bool {
	for _, participantID := range audience {
		if participantID == actorID {
			return true
		}
	}
	return false
}

func worldPresenceTestDeclaration() (domainmeeting.TaskMeetingDeclaration, []string, []domainmeeting.WorldActorBinding) {
	audience := []string{"mio", "shiro", "aka", "ao", "kin", "gin", "midori", "kuro"}
	bindings := make([]domainmeeting.WorldActorBinding, 0, len(audience))
	for _, actor := range audience {
		bindings = append(bindings, domainmeeting.WorldActorBinding{CoreActorID: actor, WorldActorID: "world-" + actor})
	}
	declaration := domainmeeting.TaskMeetingDeclaration{RegistrationKey: domainmeeting.TaskMeetingRegistrationKey, OwnerUserID: "owner-ren", Revision: 1, DataScope: "user",
		CoordinatorActorID: "mio", Audience: audience, WorldActorBindings: bindings, WorldBaseURL: "http://127.0.0.1:8080", WorldCredentialEnv: "REN_WORLD_TOKEN",
		WorldID: "home-world", TimelineID: "main-timeline", TimelineEpoch: "epoch-17", Rooms: domainmeeting.RoomRefs{Living: "room-living", Dining: "room-dining"},
		Timing: modulecore.TaskTiming{Timezone: domainmeeting.TimezoneJST, AllowedWindows: []modulecore.TaskTimeWindow{}, Recurrence: &modulecore.TaskRecurrence{Frequency: modulecore.TaskRecurrenceDaily, Times: []string{"08:00", "12:00", "17:00"}, Weekdays: []time.Weekday{}}}, MeetingDeadlineAfterSecs: 3600}
	return declaration, audience, bindings
}

func TestConfiguredTaskMeetingGatherClientUsesFrozenScopeAndDistinctLifeCredential(t *testing.T) {
	declaration, _, _ := worldPresenceTestDeclaration()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer server.Close()
	declaration.WorldBaseURL = server.URL
	t.Setenv(declaration.WorldCredentialEnv, "reader-token")
	lifePath := filepath.Join(t.TempDir(), "life.token")
	if err := os.WriteFile(lifePath, []byte("life-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := NewConfiguredWorldGatherClient(declaration, lifePath, time.Second)
	if err != nil {
		t.Fatalf("build scoped gather client: %v", err)
	}
	if !matchesConfiguredReadScope(client.ReadScope(), declaration) || requests.Load() != 0 {
		t.Fatalf("gather client scope=%+v requests=%d; want exact frozen scope and no request", client.ReadScope(), requests.Load())
	}
	if err := os.WriteFile(lifePath, []byte("reader-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewConfiguredWorldGatherClient(declaration, lifePath, time.Second); err == nil {
		t.Fatal("life token identical to frozen reader token was accepted")
	}
	if requests.Load() != 0 {
		t.Fatalf("client construction sent %d WORLD requests", requests.Load())
	}
}

var errWorldGatherResponseLost = errors.New("injected WORLD response loss after committed command")

type taskMeetingGatherWorldFixture struct {
	declaration     domainmeeting.TaskMeetingDeclaration
	now             func() time.Time
	actors          map[string]worldread.Actor
	events          []worldread.Event
	commands        map[string]worldread.CommandResult
	actions         map[string]int
	actionsByActor  map[string]int
	commandAttempts map[string]int
	movePayloads    []worldread.HomeActionPayload
	loseStartActor  string
	loseFinishActor string
	stateSeq        uint64
	snapshotCalls   int
}

func newTaskMeetingGatherWorldFixture(declaration domainmeeting.TaskMeetingDeclaration, bindings []domainmeeting.WorldActorBinding, assignments []domainmeeting.WorldSeatAssignment, now func() time.Time) *taskMeetingGatherWorldFixture {
	fixture := &taskMeetingGatherWorldFixture{declaration: declaration, now: now, actors: map[string]worldread.Actor{},
		commands: map[string]worldread.CommandResult{}, actions: map[string]int{}, actionsByActor: map[string]int{}, commandAttempts: map[string]int{}}
	for _, binding := range bindings {
		fixture.actors[binding.WorldActorID] = worldread.Actor{ActorID: binding.WorldActorID, Present: true, RoomID: "outside-meeting-venue"}
		for _, assignment := range assignments {
			if assignment.ActorID == binding.CoreActorID {
				actor := fixture.actors[binding.WorldActorID]
				actor.SlotID = assignment.SlotID
				fixture.actors[binding.WorldActorID] = actor
				break
			}
		}
	}
	return fixture
}

func (fixture *taskMeetingGatherWorldFixture) ReadScope() worldread.ReadScope {
	ids := make([]string, 0, len(fixture.declaration.WorldActorBindings))
	for _, binding := range fixture.declaration.WorldActorBindings {
		ids = append(ids, binding.WorldActorID)
	}
	sort.Strings(ids)
	return worldread.ReadScope{BaseURL: fixture.declaration.WorldBaseURL, WorldID: fixture.declaration.WorldID,
		TimelineID: fixture.declaration.TimelineID, TimelineEpoch: fixture.declaration.TimelineEpoch, ActorIDs: ids}
}

func (fixture *taskMeetingGatherWorldFixture) Snapshot(ctx context.Context) (worldread.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return worldread.Snapshot{}, err
	}
	fixture.snapshotCalls++
	actors := make([]worldread.Actor, 0, len(fixture.actors))
	for _, binding := range fixture.declaration.WorldActorBindings {
		actors = append(actors, fixture.actors[binding.WorldActorID])
	}
	hash := sha256.Sum256([]byte("taskmeeting gathering fixture snapshot"))
	return worldread.Snapshot{SchemaVersion: 1, WorldID: fixture.declaration.WorldID, TimelineID: fixture.declaration.TimelineID,
		TimelineEpoch: fixture.declaration.TimelineEpoch, StateSeq: fixture.stateSeq + 1, StateHash: hex.EncodeToString(hash[:]), Actors: actors}, nil
}

func (fixture *taskMeetingGatherWorldFixture) Events(ctx context.Context, after uint64) (worldread.EventBatch, error) {
	if err := ctx.Err(); err != nil {
		return worldread.EventBatch{}, err
	}
	events := make([]worldread.Event, 0, len(fixture.events))
	for _, event := range fixture.events {
		if event.Seq > after {
			events = append(events, event)
		}
	}
	return worldread.EventBatch{Events: events, NextSeq: fixture.stateSeq, Done: true}, nil
}

func (fixture *taskMeetingGatherWorldFixture) LookupCommand(ctx context.Context, key, action string, payload worldread.HomeActionPayload) (worldread.CommandResult, error) {
	result, found := fixture.commands[key]
	if !found {
		return result, errors.New("no receipt")
	}
	if result.Receipt.Status == "rejected" {
		return result, worldread.ErrCommandRejected
	}
	return result, nil
}
func (fixture *taskMeetingGatherWorldFixture) Command(ctx context.Context, key, action string, payload worldread.HomeActionPayload) (worldread.CommandResult, error) {
	if err := ctx.Err(); err != nil {
		return worldread.CommandResult{}, err
	}
	fixture.commandAttempts[action+"\x00"+payload.ActorID]++
	if existing, ok := fixture.commands[key]; ok {
		return existing, nil
	}
	actor, ok := fixture.actors[payload.ActorID]
	if !ok {
		return worldread.CommandResult{}, errors.New("fake WORLD rejected foreign actor")
	}
	if action == worldread.HomeActionMove {
		fixture.movePayloads = append(fixture.movePayloads, payload)
		activityID := "taskmeeting-move-" + payload.ActorID
		dueAt := fixture.now().Add(time.Minute).UTC()
		routeID := "route-" + payload.ActorID
		sceneHash := strings.Repeat("b", 64)
		actor.ActivityID, actor.ActivityKind, actor.TargetRoomID, actor.TargetSlotID = activityID, "move", payload.RoomID, payload.SlotID
		actor.ActivityDueAt, actor.ActivityStartedAt, actor.MovePhase = dueAt, fixture.now().UTC(), "in_transit"
		actor.MoveRouteID, actor.HomeSceneSHA256 = routeID, sceneHash
		fixture.actors[payload.ActorID] = actor
		result := fixture.appendGatherEvent(key, "life.home.move.started", map[string]any{"actor_id": payload.ActorID,
			"activity_id": activityID, "activity_kind": "move", "target_room_id": payload.RoomID, "slot_id": payload.SlotID, "route_id": routeID,
			"scene_sha256": sceneHash, "started_at": actor.ActivityStartedAt, "due_at": dueAt})
		if payload.ActorID == fixture.loseStartActor {
			fixture.loseStartActor = ""
			return worldread.CommandResult{}, errWorldGatherResponseLost
		}
		return result, nil
	}
	if action != worldread.HomeActionFinish || actor.ActivityKind != "move" || actor.ActivityID != payload.ActivityID || fixture.now().Before(actor.ActivityDueAt) {
		return worldread.CommandResult{}, errors.New("fake WORLD rejected non-owned or not-due finish")
	}
	target, activityID, routeID, sceneHash := actor.TargetRoomID, actor.ActivityID, actor.MoveRouteID, actor.HomeSceneSHA256
	actor.RoomID, actor.SlotID, actor.ActivityID, actor.ActivityKind, actor.TargetRoomID, actor.TargetSlotID = target, actor.TargetSlotID, "", "", "", ""
	actor.MovePhase, actor.MoveRouteID, actor.ActivityDueAt, actor.ActivityStartedAt = "", "", time.Time{}, time.Time{}
	fixture.actors[payload.ActorID] = actor
	result := fixture.appendGatherEvent(key, "life.home.move.arrived", map[string]any{"actor_id": payload.ActorID,
		"activity_id": activityID, "room_id": target, "slot_id": actor.SlotID, "route_id": routeID, "scene_sha256": sceneHash})
	if payload.ActorID == fixture.loseFinishActor {
		fixture.loseFinishActor = ""
		return worldread.CommandResult{}, errWorldGatherResponseLost
	}
	return result, nil
}

func (fixture *taskMeetingGatherWorldFixture) appendGatherEvent(key, kind string, payload map[string]any) worldread.CommandResult {
	fixture.stateSeq++
	encoded, _ := json.Marshal(payload)
	event := worldread.Event{Seq: fixture.stateSeq, TransactionID: "transaction-" + key, EventID: "event-" + key, Kind: kind, Payload: encoded, RecordedAt: fixture.now().UTC()}
	fixture.events = append(fixture.events, event)
	result := worldread.CommandResult{SchemaVersion: 1, Receipt: worldread.CommandReceipt{ReceiptID: "receipt-" + key, Status: "committed",
		TransactionID: event.TransactionID, EventIDs: []string{event.EventID}, FirstSeq: event.Seq, LastSeq: event.Seq, StateSeq: event.Seq, RecordedAt: event.RecordedAt}}
	fixture.commands[key] = result
	fixture.actions[kind]++
	actorID, _ := payload["actor_id"].(string)
	fixture.actionsByActor[kind+"\x00"+actorID]++
	return result
}

func (fixture *taskMeetingGatherWorldFixture) actionCount(action string) int {
	kind := "life.home.move.started"
	if action == worldread.HomeActionFinish {
		kind = "life.home.move.arrived"
	}
	return fixture.actions[kind]
}

func (fixture *taskMeetingGatherWorldFixture) actionCountForActor(action, actorID string) int {
	kind := "life.home.move.started"
	if action == worldread.HomeActionFinish {
		kind = "life.home.move.arrived"
	}
	return fixture.actionsByActor[kind+"\x00"+actorID]
}

func (fixture *taskMeetingGatherWorldFixture) commandAttemptsForActor(action, actorID string) int {
	return fixture.commandAttempts[action+"\x00"+actorID]
}

func (fixture *taskMeetingGatherWorldFixture) replaceActorWithForeignMove(actorID, destination string) {
	actor := fixture.actors[actorID]
	actor.ActivityID, actor.ActivityKind, actor.TargetRoomID = "foreign-move-instance", "move", destination
	actor.MovePhase, actor.MoveRouteID, actor.HomeSceneSHA256 = "in_transit", "foreign-route", strings.Repeat("c", 64)
	actor.ActivityDueAt = fixture.now().Add(-time.Second)
	fixture.actors[actorID] = actor
}
