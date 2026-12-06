package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	workstreampersistence "github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/persistence/workstream"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestRuntimeLivingMeetingProjectReadsLatestOccurrenceAndScopedAttendance(t *testing.T) {
	setTaskMeetingWorldReadCredential(t)
	cfg := validRuntimeTaskMeetingConfig()
	registration := taskMeetingReceiptForConfig(t, cfg)
	location, err := time.LoadLocation(taskmeeting.TimezoneJST)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, time.November, 18, 8, 30, 0, 0, location)
	key := taskmeeting.OccurrenceKey{ScheduleID: registration.ScheduleID, LocalDate: now.Format("2006-01-02"), Slot: "08:00", Timezone: taskmeeting.TimezoneJST}
	owner := &taskMeetingOccurrenceTestOwner{registration: registration, pin: taskMeetingOccurrencePinFixture(key, registration), pinFound: true}
	deps := taskMeetingOccurrenceDependencies(owner)
	deps.taskMeetingScheduleID = registration.ScheduleID
	deps.taskMeetingBindingsReady = true
	store, err := workstreampersistence.NewSQLiteStore(filepath.Join(t.TempDir(), "living-meeting.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	deps.workstreamStore = store

	declaration, err := taskMeetingDeclarationFromRuntimeConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	configSnapshot := runtimeTaskMeetingConfigSnapshot(registration, declaration, cfg, registeredMeetingActors(), registeredMeetingCoders()...)
	meeting, err := taskmeeting.NewOccurrence(configSnapshot, key)
	if err != nil {
		t.Fatal(err)
	}
	meeting, err = meeting.BeginGathering(meeting.Guard(), now)
	if err != nil {
		t.Fatal(err)
	}
	observedAt := now.Add(time.Minute)
	stateHash := fmt.Sprintf("%x", sha256.Sum256([]byte("fixture world snapshot")))
	scopeEvidence := taskmeeting.WorldScopeEvidence{
		EvidenceID: modulecore.NewEvidenceID(), Key: key, Generation: meeting.Generation, Epoch: meeting.Epoch,
		Snapshot: taskmeeting.WorldSnapshotEvidence{WorldID: cfg.WorldProjection.WorldID, TimelineID: cfg.WorldProjection.TimelineID, TimelineEpoch: cfg.WorldProjection.TimelineEpoch,
			StateSeq: 1, StateHash: stateHash, OwnerProofID: modulecore.NewEvidenceID()},
		ThreadID: modulecore.NewThreadID(), LivingRoomRef: cfg.Heartbeat.Routine.DailyReportMeetings.LivingRoomRef,
		DiningRoomRef: cfg.Heartbeat.Routine.DailyReportMeetings.DiningRoomRef, Audience: append([]string(nil), configSnapshot.ConfiguredActors...),
		ObservedAt: observedAt, ValidUntil: observedAt.Add(20 * time.Minute),
	}
	meeting, err = meeting.ConfirmWorldScope(meeting.Guard(), scopeEvidence)
	if err != nil {
		t.Fatal(err)
	}
	for index, actor := range cfg.Heartbeat.Routine.DailyReportMeetings.Actors[:2] {
		presence := taskmeeting.PresenceEvidence{EvidenceID: modulecore.NewEvidenceID(), Key: key, Generation: meeting.Generation, Epoch: meeting.Epoch,
			ScopeEvidenceID: scopeEvidence.EvidenceID, Snapshot: scopeEvidence.Snapshot, ActorID: actor.CoreActorID, WorldActorID: actor.WorldActorID,
			Present: index == 0, ObservedAt: observedAt.Add(time.Second), ValidUntil: observedAt.Add(20 * time.Minute)}
		if presence.Present {
			presence.RoomRef = cfg.Heartbeat.Routine.DailyReportMeetings.LivingRoomRef
		}
		meeting, err = meeting.RecordPresence(meeting.Guard(), presence)
		if err != nil {
			t.Fatal(err)
		}
	}
	writeScope, err := tool.NewToolExecutionScope("living-meeting-fixture", tool.ActorKindAgent,
		cfg.Heartbeat.Routine.DailyReportMeetings.CoordinatorActorID, cfg.LocalAgentOps.UserID,
		[]string{tool.DataScopeUser}, tool.AuthenticationSourceAgentOrchestrator)
	if err != nil {
		t.Fatal(err)
	}
	access := taskmeeting.StoreAccess{CoordinatorActorID: declaration.CoordinatorActorID, OwnerUserID: declaration.OwnerUserID,
		Audience: append([]string(nil), declaration.Audience...), AuthorityEvidence: registration.RegistrationEvidenceID}
	if _, err := store.LoadOrCreateMeetingOccurrence(tool.WithToolExecutionScope(context.Background(), writeScope), access, key, meeting); err != nil {
		t.Fatal(err)
	}

	executor := &runtimeTaskMeetingOccurrenceExecutor{cfg: cfg, deps: deps, actors: registeredMeetingActors(), coders: registeredMeetingCoders()}
	projected, err := runtimeLivingMeetingProject(context.Background(), executor, now)
	if err != nil {
		t.Fatalf("runtimeLivingMeetingProject() error=%v", err)
	}
	if projected.LatestOccurrence == nil || projected.LatestOccurrence.OccurrenceID != key.String() || projected.LatestOccurrence.Status != taskmeeting.StatusGathering || projected.LatestOccurrence.FacilitatorID != declaration.CoordinatorActorID {
		t.Fatalf("latest occurrence projection=%+v", projected.LatestOccurrence)
	}
	if len(projected.LatestOccurrence.ParticipantIDs) != len(meeting.Participants) {
		t.Fatalf("latest occurrence participants=%v want=%v", projected.LatestOccurrence.ParticipantIDs, meeting.Participants)
	}
	if projected.LatestOccurrence.ParticipantIDs[0] != "mio" || projected.LatestOccurrence.ParticipantIDs[1] != "shiro" ||
		projected.LatestOccurrence.ParticipantIDs[2] != "kuro" || projected.LatestOccurrence.ParticipantIDs[3] != "midori" {
		t.Fatalf("latest occurrence missing book-club agents: %v", projected.LatestOccurrence.ParticipantIDs)
	}
	for index, participantID := range meeting.Participants {
		if projected.LatestOccurrence.ParticipantIDs[index] != participantID {
			t.Fatalf("latest occurrence participant[%d]=%q want=%q", index, projected.LatestOccurrence.ParticipantIDs[index], participantID)
		}
	}
	if len(projected.Participants) != 8 || len(projected.Participants[0].Slots) != 3 {
		t.Fatalf("participants/slots=%d/%d", len(projected.Participants), len(projected.Participants[0].Slots))
	}
	byActor := make(map[string]runtimeLivingMeetingParticipantDTO, len(projected.Participants))
	for _, participant := range projected.Participants {
		byActor[participant.ParticipantID] = participant
	}
	for actorID, want := range map[string]string{"mio": "present", "shiro": "absent", "kuro": "unknown"} {
		got := byActor[actorID].Slots[0]
		if got.AttendanceStatus != want {
			t.Errorf("%s attendance=%q want=%q", actorID, got.AttendanceStatus, want)
		}
		if want == "unknown" && got.AttendanceObservedAt != nil {
			t.Errorf("unknown %s has timestamp %v", actorID, got.AttendanceObservedAt)
		}
		if want != "unknown" && got.AttendanceObservedAt == nil {
			t.Errorf("observed %s is missing timestamp", actorID)
		}
	}
}
