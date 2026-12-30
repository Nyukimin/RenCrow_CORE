package taskmeeting

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/config"
	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/worldread"
	appmeeting "github.com/Nyukimin/RenCrow_CORE/internal/application/taskmeeting"
	domainmeeting "github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
)

// TaskMeetingWorldGatherClient is the narrow authenticated boundary needed to
// reconcile one frozen meeting's actor movement and its lifecycle receipts.
type TaskMeetingWorldGatherClient interface {
	ReadScope() worldread.ReadScope
	Snapshot(context.Context) (worldread.Snapshot, error)
	Events(context.Context, uint64) (worldread.EventBatch, error)
	Command(context.Context, string, string, worldread.HomeActionPayload) (worldread.CommandResult, error)
	LookupCommand(context.Context, string, string, worldread.HomeActionPayload) (worldread.CommandResult, error)
}

type taskMeetingWorldGatherClient struct {
	read *worldread.Client
	life *worldread.LifeClient
}

func (client *taskMeetingWorldGatherClient) ReadScope() worldread.ReadScope {
	return client.read.ReadScope()
}
func (client *taskMeetingWorldGatherClient) Snapshot(ctx context.Context) (worldread.Snapshot, error) {
	return client.read.Snapshot(ctx)
}
func (client *taskMeetingWorldGatherClient) Events(ctx context.Context, after uint64) (worldread.EventBatch, error) {
	return client.read.Events(ctx, after)
}
func (client *taskMeetingWorldGatherClient) Command(ctx context.Context, key, action string, payload worldread.HomeActionPayload) (worldread.CommandResult, error) {
	return client.life.Command(ctx, key, action, payload)
}
func (client *taskMeetingWorldGatherClient) LookupCommand(ctx context.Context, key, action string, payload worldread.HomeActionPayload) (worldread.CommandResult, error) {
	return client.life.LookupCommand(ctx, key, action, payload)
}

// NewConfiguredWorldGatherClient resolves the frozen reader token and the
// existing owner-only, distinct life token. It builds clients without making
// a WORLD request; each client is restricted to the declaration's actors.
func NewConfiguredWorldGatherClient(declaration domainmeeting.TaskMeetingDeclaration, lifeTokenFile string, timeout time.Duration) (TaskMeetingWorldGatherClient, error) {
	if err := declaration.Validate(); err != nil || lifeTokenFile == "" {
		return nil, fmt.Errorf("TaskMeeting World gather scope is unavailable")
	}
	readCredential := os.Getenv(declaration.WorldCredentialEnv)
	if readCredential == "" {
		return nil, fmt.Errorf("TaskMeeting World gather reader credential is unavailable")
	}
	lifeCredential, err := config.ReadRoutineWorldLifeBearerToken(lifeTokenFile)
	if err != nil {
		return nil, fmt.Errorf("TaskMeeting World gather life credential is unavailable: %w", err)
	}
	if readCredential == lifeCredential {
		return nil, fmt.Errorf("TaskMeeting World gather life credential must be distinct from the frozen reader credential")
	}
	actors := make([]string, 0, len(declaration.WorldActorBindings))
	for _, binding := range declaration.WorldActorBindings {
		actors = append(actors, binding.WorldActorID)
	}
	read, err := worldread.New(worldread.Config{BaseURL: declaration.WorldBaseURL, Credential: readCredential,
		WorldID: declaration.WorldID, TimelineID: declaration.TimelineID, TimelineEpoch: declaration.TimelineEpoch,
		ActorIDs: actors, Timeout: timeout})
	if err != nil {
		return nil, err
	}
	life, err := worldread.NewLife(worldread.LifeConfig{BaseURL: declaration.WorldBaseURL, Credential: lifeCredential,
		WorldID: declaration.WorldID, TimelineID: declaration.TimelineID, TimelineEpoch: declaration.TimelineEpoch,
		ActorIDs: actors, Timeout: timeout})
	if err != nil {
		return nil, err
	}
	if !sameWorldReadScope(read.ReadScope(), worldread.ReadScope{BaseURL: declaration.WorldBaseURL, WorldID: declaration.WorldID,
		TimelineID: declaration.TimelineID, TimelineEpoch: declaration.TimelineEpoch, ActorIDs: actors}) {
		return nil, fmt.Errorf("TaskMeeting World gather reader scope differs from frozen declaration")
	}
	return &taskMeetingWorldGatherClient{read: read, life: life}, nil
}

type worldGatherActor struct {
	attempt uint32
	coreID  string
	worldID string
	target  string
	actor   worldread.Actor
}

func ensureTaskMeetingGather(ctx context.Context, owner *WorldPresenceOwner, request domainmeeting.WorldObservationRequest, declaration domainmeeting.TaskMeetingDeclaration, verified *worldread.Snapshot, recoverLegacy bool) error {
	if owner == nil || owner.GatherClientFactory == nil || owner.AuthorizeGather == nil {
		return fmt.Errorf("%w: TaskMeeting WORLD gathering is not configured", appmeeting.ErrUnavailable)
	}
	if !worldGatherBindingsWithinDeclaration(declaration.WorldActorBindings, request.Audience, request.ActorBindings) {
		return fmt.Errorf("%w: WORLD gather actors differ from the occurrence audience", appmeeting.ErrUnavailable)
	}
	client, err := owner.GatherClientFactory()
	if err != nil || client == nil {
		return fmt.Errorf("%w: TaskMeeting WORLD life client unavailable", appmeeting.ErrUnavailable)
	}
	reader, ok := owner.SnapshotReader.(TaskMeetingWorldSnapshotScopeReader)
	if !ok || !sameWorldReadScope(client.ReadScope(), reader.ReadScope()) {
		return fmt.Errorf("%w: TaskMeeting WORLD gather client differs from frozen reader scope", appmeeting.ErrUnavailable)
	}
	snapshot, err := client.Snapshot(ctx)
	if err != nil {
		// Classify the typed World read result before discarding transport details.
		reason := appmeeting.ErrWorldSnapshotUnavailable
		switch {
		case errors.Is(err, worldread.ErrUnauthorized), errors.Is(err, worldread.ErrForbidden):
			reason = appmeeting.ErrWorldSnapshotDenied
		case errors.Is(err, worldread.ErrContract), errors.Is(err, worldread.ErrNotFound), errors.Is(err, worldread.ErrInvalidConfig), errors.Is(err, worldread.ErrResyncRequired):
			reason = appmeeting.ErrWorldSnapshotInvalid
		}
		return errors.Join(appmeeting.ErrUnavailable, reason)
	}
	if snapshot.WorldID != declaration.WorldID || snapshot.TimelineID != declaration.TimelineID || snapshot.TimelineEpoch != declaration.TimelineEpoch ||
		len(snapshot.Actors) != len(declaration.WorldActorBindings) {
		return fmt.Errorf("%w: WORLD gather snapshot differs from frozen registration scope", appmeeting.ErrUnavailable)
	}
	actors := make(map[string]worldread.Actor, len(snapshot.Actors))
	for _, actor := range snapshot.Actors {
		if _, exists := actors[actor.ActorID]; exists {
			return fmt.Errorf("%w: WORLD gather snapshot actor scope is ambiguous", appmeeting.ErrUnavailable)
		}
		actors[actor.ActorID] = actor
	}
	members := make([]worldGatherActor, 0, len(request.ActorBindings))
	for _, binding := range request.ActorBindings {
		actor, found := actors[binding.WorldActorID]
		if !found {
			return fmt.Errorf("%w: WORLD gather snapshot omitted a frozen actor", appmeeting.ErrUnavailable)
		}
		members = append(members, worldGatherActor{coreID: binding.CoreActorID, worldID: binding.WorldActorID, target: declaration.Rooms.Living, actor: actor})
	}
	var pending bool
	if recoverLegacy {
		legacyRequest := request
		legacyRequest.SeatAssignments = nil
		for _, member := range members {
			legacyStart, intentErr := gatherIntent(legacyRequest, member, domainmeeting.WorldGatherPhaseStart, domainmeeting.WorldGatherCommandReceipt{})
			if intentErr != nil {
				return intentErr
			}
			persisted, outcome, found, findErr := latestGatherStart(ctx, owner, legacyStart, snapshot.StateSeq, false)
			if findErr != nil {
				return findErr
			}
			if !found || outcome.RejectionReason != "" {
				continue
			}
			if outcome.Receipt.ActivityID != "" {
				finish, finishErr := gatherIntentWithSlot(persisted.Scope, worldGatherActor{coreID: persisted.ActorID,
					worldID: persisted.WorldActorID, target: persisted.TargetRoomID, attempt: persisted.Attempt},
					domainmeeting.WorldGatherPhaseFinish, outcome.Receipt, gatherTargetSlot(persisted))
				if finishErr != nil {
					return finishErr
				}
				_, finishOutcome, finishFound, findErr := owner.EventStore.FindTaskMeetingWorldGather(ctx, finish, owner.TaskReader, owner.AuthorizeRead)
				if findErr != nil {
					return findErr
				}
				if finishFound && finishOutcome.Receipt.EventID != "" {
					if err := finishOutcome.ValidateFor(finish); err != nil {
						return err
					}
					continue
				}
			}
			if err := reconcileGatherActor(ctx, owner, client, persisted, member.actor, snapshot.StateSeq, ownerWorldNow(owner).Before(request.ValidUntil)); err != nil {
				if errors.Is(err, domainmeeting.ErrNotReady) {
					pending = true
					continue
				}
				return err
			}
			if gatherTargetSlot(persisted) != "" {
				member.actor.RoomID, member.actor.SlotID = persisted.TargetRoomID, gatherTargetSlot(persisted)
				member.actor.ActivityKind, member.actor.ActivityID = "", ""
			}
		}
	}
	if pending {
		return domainmeeting.ErrNotReady
	}
	var firstWait error
	noteWait := func(kind appmeeting.GatherWaitKind, i int) {
		pending = true
		if firstWait == nil {
			firstWait = appmeeting.GatherWait{Kind: kind, Member: i + 1}
		}
	}
	seatOwners := meetingSeatOwnersByPhysicalSlot(request.SeatAssignments)
	for i, member := range members {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !member.actor.Present {
			noteWait(appmeeting.GatherPresenceUnproven, i)
			continue
		}
		if isRegularMeetingDepartureSlot(member.actor.SlotID) ||
			(member.actor.ActivityKind == "move" && isRegularMeetingDepartureSlot(member.actor.TargetSlotID)) {
			noteWait(appmeeting.GatherOrdinarySeat, i) // The normal home owner owns the slot release.
			continue
		}
		if ownerID, occupiedTarget := seatOwners[meetingPhysicalSeatID(member.actor.SlotID)]; member.actor.SlotID != "" && occupiedTarget && ownerID != member.coreID {
			if member.actor.ActivityKind != "" && member.actor.ActivityKind != "move" {
				noteWait(appmeeting.GatherActivity, i)
				continue
			}
			vacateIntent, intentErr := gatherIntentWithSlot(request, member, domainmeeting.WorldGatherPhaseStart, domainmeeting.WorldGatherCommandReceipt{}, "")
			if intentErr != nil {
				return intentErr
			}
			if err := reconcileGatherActor(ctx, owner, client, vacateIntent, member.actor, snapshot.StateSeq, ownerWorldNow(owner).Before(request.ValidUntil)); err != nil {
				if errors.Is(err, domainmeeting.ErrNotReady) {
					noteWait(appmeeting.GatherMovePending, i)
					continue
				}
				return err
			}
			member.actor.RoomID, member.actor.SlotID = declaration.Rooms.Living, ""
			member.actor.ActivityKind, member.actor.ActivityID = "", ""
			member.actor.TargetRoomID, member.actor.TargetSlotID = "", ""
			member.actor.MovePhase, member.actor.MoveRouteID = "", ""
			member.actor.ActivityDueAt = time.Time{}
			continue
		}
	}
	if pending {
		return firstWait
	}
	for i, member := range members {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !member.actor.Present {
			return appmeeting.GatherWait{Kind: appmeeting.GatherPresenceUnproven, Member: i + 1}
		}
		if isRegularMeetingDepartureSlot(member.actor.SlotID) ||
			(member.actor.ActivityKind == "move" && isRegularMeetingDepartureSlot(member.actor.TargetSlotID)) {
			return appmeeting.GatherWait{Kind: appmeeting.GatherOrdinarySeat, Member: i + 1}
		}
		if member.actor.ActivityKind != "" && member.actor.ActivityKind != "move" {
			return appmeeting.GatherWait{Kind: appmeeting.GatherActivity, Member: i + 1}
		}
		startIntent, intentErr := gatherIntent(request, member, domainmeeting.WorldGatherPhaseStart, domainmeeting.WorldGatherCommandReceipt{})
		if intentErr != nil {
			return intentErr
		}
		if err := reconcileGatherActor(ctx, owner, client, startIntent, member.actor, snapshot.StateSeq, ownerWorldNow(owner).Before(request.ValidUntil)); err != nil {
			if errors.Is(err, domainmeeting.ErrNotReady) {
				noteWait(appmeeting.GatherMovePending, i)
				continue
			}
			return err
		}
	}
	if pending {
		return firstWait
	}
	if len(request.SeatAssignments) > 0 {
		refreshed, refreshErr := client.Snapshot(ctx)
		if refreshErr != nil || refreshed.WorldID != declaration.WorldID || refreshed.TimelineID != declaration.TimelineID || refreshed.TimelineEpoch != declaration.TimelineEpoch || len(refreshed.Actors) != len(declaration.WorldActorBindings) {
			return fmt.Errorf("%w: WORLD snapshot unavailable after clearing conflicting meeting seats", appmeeting.ErrUnavailable)
		}
		membersByWorldID := make(map[string]*worldGatherActor, len(members))
		for index := range members {
			membersByWorldID[members[index].worldID] = &members[index]
		}
		for _, actor := range refreshed.Actors {
			if member, exists := membersByWorldID[actor.ActorID]; exists {
				member.actor = actor
			}
		}
		snapshot = refreshed
		pending = false
		for _, member := range members {
			if ownerID, occupiedTarget := seatOwners[meetingPhysicalSeatID(member.actor.SlotID)]; member.actor.SlotID != "" && occupiedTarget && ownerID != member.coreID {
				pending = true
				break
			}
		}
		if pending {
			return domainmeeting.ErrNotReady
		}
	}
	final, err := client.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("%w: final WORLD gather snapshot unavailable", appmeeting.ErrUnavailable)
	}
	if final.WorldID != declaration.WorldID || final.TimelineID != declaration.TimelineID || final.TimelineEpoch != declaration.TimelineEpoch || len(final.Actors) != len(declaration.WorldActorBindings) {
		return fmt.Errorf("%w: final WORLD gather snapshot differs from frozen scope", appmeeting.ErrUnavailable)
	}
	finalActors := make(map[string]worldread.Actor, len(final.Actors))
	for _, actor := range final.Actors {
		if _, exists := finalActors[actor.ActorID]; exists {
			return fmt.Errorf("%w: final WORLD gather snapshot actor scope is ambiguous", appmeeting.ErrUnavailable)
		}
		finalActors[actor.ActorID] = actor
	}
	for _, binding := range request.ActorBindings {
		actor, ok := finalActors[binding.WorldActorID]
		if !ok || !actor.Present || actor.RoomID != declaration.Rooms.Living || actor.SlotID != meetingSlotForActor(request, binding.CoreActorID) || actor.ActivityKind != "" || actor.MovePhase != "" {
			return domainmeeting.ErrNotReady
		}
	}
	if verified != nil {
		*verified = final
	}
	return nil
}

// SettlePendingGather finishes only already persisted TaskMeeting moves. It
// never prepares a start intent, so terminal occurrences cannot create new
// movement while still recovering a due finish after scheduler deferral.
func (owner *WorldPresenceOwner) SettlePendingGather(ctx context.Context, request domainmeeting.WorldObservationRequest, declaration domainmeeting.TaskMeetingDeclaration) error {
	if owner == nil || owner.EventStore == nil || owner.TaskReader == nil || owner.AuthorizeRead == nil {
		return appmeeting.ErrUnavailable
	}
	if !worldGatherBindingsWithinDeclaration(declaration.WorldActorBindings, request.Audience, request.ActorBindings) {
		return fmt.Errorf("%w: pending WORLD gather actors differ from the occurrence audience", appmeeting.ErrUnavailable)
	}
	type persistedGather struct {
		binding domainmeeting.WorldActorBinding
		intent  domainmeeting.WorldGatherCommandIntent
	}
	persistedMoves := make([]persistedGather, 0, len(request.ActorBindings))
	unknownStart := false
	for index, binding := range request.ActorBindings {
		member := worldGatherActor{coreID: binding.CoreActorID, worldID: binding.WorldActorID, target: declaration.Rooms.Living}
		starts := make([]domainmeeting.WorldGatherCommandIntent, 0, 3)
		assigned, err := gatherIntent(request, member, domainmeeting.WorldGatherPhaseStart, domainmeeting.WorldGatherCommandReceipt{})
		if err != nil {
			return err
		}
		starts = append(starts, assigned)
		if len(request.SeatAssignments) > 0 {
			staging, stagingErr := gatherIntentWithSlot(request, member, domainmeeting.WorldGatherPhaseStart, domainmeeting.WorldGatherCommandReceipt{}, "")
			if stagingErr != nil {
				return stagingErr
			}
			starts = append(starts, staging)
		}
		legacyRequest := request
		legacyRequest.SeatAssignments = nil
		legacy, legacyErr := gatherIntentWithSlot(legacyRequest, worldGatherActor{coreID: binding.CoreActorID, worldID: binding.WorldActorID,
			target: legacyGatherTargetRoom(declaration, index)}, domainmeeting.WorldGatherPhaseStart, domainmeeting.WorldGatherCommandReceipt{}, "")
		if legacyErr != nil {
			return legacyErr
		}
		starts = append(starts, legacy)
		var persisted domainmeeting.WorldGatherCommandIntent
		var startOutcome domainmeeting.WorldGatherCommandOutcome
		found := false
		for _, candidate := range starts {
			persisted, startOutcome, found, err = latestGatherStart(ctx, owner, candidate, 0, true)
			if err != nil || found {
				break
			}
		}
		if err != nil {
			return err
		}
		if !found {
			continue
		}
		if startOutcome.Receipt.ReceiptID == "" {
			if owner.GatherClientFactory == nil || owner.AuthorizeGather == nil {
				unknownStart = true
				continue
			}
			client, err := owner.GatherClientFactory()
			if err != nil || client == nil || !matchesConfiguredReadScope(client.ReadScope(), declaration) {
				return appmeeting.ErrUnavailable
			}
			result, lookupErr := client.LookupCommand(ctx, persisted.StableKey, worldread.HomeActionMove, worldread.HomeActionPayload{ActorID: persisted.WorldActorID, RoomID: persisted.TargetRoomID, SlotID: gatherTargetSlot(persisted)})
			if lookupErr != nil && !errors.Is(lookupErr, worldread.ErrCommandRejected) {
				unknownStart = true
				continue
			}
			startOutcome, err = recordGatherStart(ctx, owner, client, persisted, result, lookupErr)
			if err != nil {
				return err
			}
		}
		if startOutcome.RejectionReason != "" {
			continue
		}
		if err := startOutcome.ValidateFor(persisted); err != nil {
			return err
		}
		finish, err := gatherIntentWithSlot(persisted.Scope, worldGatherActor{coreID: persisted.ActorID, worldID: persisted.WorldActorID,
			target: persisted.TargetRoomID, attempt: persisted.Attempt}, domainmeeting.WorldGatherPhaseFinish, startOutcome.Receipt, gatherTargetSlot(persisted))
		if err != nil {
			return err
		}
		_, finishOutcome, finishFound, err := owner.EventStore.FindTaskMeetingWorldGather(ctx, finish, owner.TaskReader, owner.AuthorizeRead)
		if err != nil {
			return err
		}
		if finishFound && finishOutcome.Receipt.EventID != "" {
			if err := finishOutcome.ValidateFor(finish); err != nil {
				return err
			}
			continue
		}
		persistedMoves = append(persistedMoves, persistedGather{binding: binding, intent: persisted})
	}
	if len(persistedMoves) == 0 {
		if unknownStart {
			return domainmeeting.ErrNotReady
		}
		return nil
	}
	if owner.GatherClientFactory == nil || owner.AuthorizeGather == nil {
		return fmt.Errorf("%w: persisted TaskMeeting gather move for %q still needs settlement", appmeeting.ErrUnavailable, persistedMoves[0].binding.CoreActorID)
	}
	client, err := owner.GatherClientFactory()
	if err != nil || client == nil {
		return fmt.Errorf("%w: TaskMeeting WORLD life client unavailable", appmeeting.ErrUnavailable)
	}
	if !matchesConfiguredReadScope(client.ReadScope(), declaration) {
		return fmt.Errorf("%w: TaskMeeting gather client scope differs from frozen reader", appmeeting.ErrUnavailable)
	}
	snapshot, err := client.Snapshot(ctx)
	if err != nil {
		return fmt.Errorf("%w: TaskMeeting WORLD settlement snapshot unavailable", appmeeting.ErrUnavailable)
	}
	actors := make(map[string]worldread.Actor, len(snapshot.Actors))
	for _, actor := range snapshot.Actors {
		actors[actor.ActorID] = actor
	}
	pending := false
	for _, operation := range persistedMoves {
		binding, persisted := operation.binding, operation.intent
		actor, exists := actors[binding.WorldActorID]
		if !exists {
			pending = true
			continue
		}
		if err := reconcileGatherActor(ctx, owner, client, persisted, actor, snapshot.StateSeq, false); err != nil {
			if errors.Is(err, domainmeeting.ErrNotReady) {
				pending = true
				continue
			}
			return err
		}
	}
	if pending || unknownStart {
		return domainmeeting.ErrNotReady
	}
	return nil
}

func worldGatherBindingsWithinDeclaration(declared []domainmeeting.WorldActorBinding, audience []string, bindings []domainmeeting.WorldActorBinding) bool {
	if len(audience) == 0 || len(bindings) != len(audience) {
		return false
	}
	declaredByCore := make(map[string]string, len(declared))
	for _, binding := range declared {
		if binding.CoreActorID == "" || binding.WorldActorID == "" {
			return false
		}
		if _, exists := declaredByCore[binding.CoreActorID]; exists {
			return false
		}
		declaredByCore[binding.CoreActorID] = binding.WorldActorID
	}
	for index, binding := range bindings {
		if binding.CoreActorID != audience[index] || declaredByCore[binding.CoreActorID] != binding.WorldActorID {
			return false
		}
	}
	return true
}

func legacyGatherTargetRoom(declaration domainmeeting.TaskMeetingDeclaration, index int) string {
	if index < 4 {
		return declaration.Rooms.Living
	}
	return declaration.Rooms.Dining
}

func gatherIntent(request domainmeeting.WorldObservationRequest, member worldGatherActor, phase domainmeeting.WorldGatherCommandPhase, started domainmeeting.WorldGatherCommandReceipt) (domainmeeting.WorldGatherCommandIntent, error) {
	return gatherIntentWithSlot(request, member, phase, started, meetingSlotForActor(request, member.coreID))
}

func meetingSeatOwnersByPhysicalSlot(assignments []domainmeeting.WorldSeatAssignment) map[string]string {
	owners := make(map[string]string, len(assignments))
	for _, assignment := range assignments {
		owners[meetingPhysicalSeatID(assignment.SlotID)] = assignment.ActorID
	}
	return owners
}

func meetingPhysicalSeatID(slotID string) string {
	switch slotID {
	case "sofa", "meeting-sofa-center":
		return "meeting-sofa-center"
	case "sofa-guest", "meeting-sofa-right":
		return "meeting-sofa-right"
	case "sofa-left", "meeting-sofa-left":
		return "meeting-sofa-left"
	case "sofa-chaise", "meeting-chaise":
		return "meeting-chaise"
	case "sofa-stool", "meeting-stool":
		return "meeting-stool"
	default:
		return slotID
	}
}

func isRegularMeetingDepartureSlot(slotID string) bool {
	return strings.HasPrefix(slotID, "desk-") || strings.HasPrefix(slotID, "sofa") || strings.HasPrefix(slotID, "dining")
}

func meetingSlotForActor(request domainmeeting.WorldObservationRequest, actorID string) string {
	for _, assignment := range request.SeatAssignments {
		if assignment.ActorID == actorID {
			return assignment.SlotID
		}
	}
	return "meeting-" + actorID
}

func gatherIntentWithSlot(request domainmeeting.WorldObservationRequest, member worldGatherActor, phase domainmeeting.WorldGatherCommandPhase, started domainmeeting.WorldGatherCommandReceipt, slotID string) (domainmeeting.WorldGatherCommandIntent, error) {
	payload := worldread.HomeActionPayload{ActorID: member.worldID, RoomID: member.target, SlotID: slotID}
	encoded, _ := json.Marshal(payload)
	intent := domainmeeting.WorldGatherCommandIntent{Attempt: member.attempt, Scope: request, ActorID: member.coreID, WorldActorID: member.worldID,
		TargetRoomID: member.target, Phase: phase, ActivityID: started.ActivityID, Payload: encoded}
	if phase == domainmeeting.WorldGatherPhaseFinish {
		intent.RouteID, intent.SceneSHA256, intent.DueAt = started.RouteID, started.SceneSHA256, started.DueAt
		start, err := gatherIntentWithSlot(request, member, domainmeeting.WorldGatherPhaseStart, domainmeeting.WorldGatherCommandReceipt{}, slotID)
		if err != nil {
			return domainmeeting.WorldGatherCommandIntent{}, err
		}
		intent.StartStableKey = start.StableKey
		intent.Payload, _ = json.Marshal(worldread.HomeActionPayload{ActorID: member.worldID, ActivityID: started.ActivityID})
	}
	stableKey, err := domainmeeting.WorldGatherCommandStableKey(intent)
	if err != nil {
		return domainmeeting.WorldGatherCommandIntent{}, err
	}
	intent.StableKey = stableKey
	return intent, nil
}

func gatherTargetSlot(intent domainmeeting.WorldGatherCommandIntent) string {
	var payload worldread.HomeActionPayload
	if json.Unmarshal(intent.Payload, &payload) != nil {
		return ""
	}
	return payload.SlotID
}

// Follow only retry attempts backed by a definitive capacity rejection. During
// settlement, a missing successor means no new operation was ever prepared.
func latestGatherStart(ctx context.Context, owner *WorldPresenceOwner, start domainmeeting.WorldGatherCommandIntent, stateSeq uint64, settling bool) (domainmeeting.WorldGatherCommandIntent, domainmeeting.WorldGatherCommandOutcome, bool, error) {
	for {
		persisted, outcome, found, err := owner.EventStore.FindTaskMeetingWorldGather(ctx, start, owner.TaskReader, owner.AuthorizeRead)
		if !found || err != nil {
			return start, outcome, found, err
		}
		if outcome.RejectionReason != "resource_conflict" || (!settling && stateSeq <= outcome.RejectedStateSeq) {
			return persisted, outcome, true, nil
		}
		start, err = persisted.StartAttempt(persisted.Attempt + 1)
		if err != nil {
			return start, outcome, false, err
		}
	}
}

func reconcileGatherActor(ctx context.Context, owner *WorldPresenceOwner, client TaskMeetingWorldGatherClient, start domainmeeting.WorldGatherCommandIntent, actor worldread.Actor, stateSeq uint64, allowNewStart bool) error {
	persisted, startOutcome, found, err := latestGatherStart(ctx, owner, start, stateSeq, !allowNewStart)
	if err != nil {
		return err
	}
	start = persisted
	if !found {
		if actor.ActivityKind == "move" {
			return domainmeeting.ErrNotReady
		}
		if actor.RoomID == start.TargetRoomID && gatherActorAtGatherTarget(actor, start) {
			return nil
		}
		if actor.ActivityKind != "" || !actor.Present {
			return domainmeeting.ErrNotReady
		}
		if !allowNewStart {
			return domainmeeting.ErrNotReady
		}
		intent, _, err := owner.EventStore.PrepareTaskMeetingWorldGather(ctx, start, owner.TaskReader, owner.AuthorizeRead, owner.AuthorizeGather)
		if err != nil {
			return err
		}
		if err := dispatchGatherStart(ctx, owner, client, intent); err != nil {
			return err
		}
		return domainmeeting.ErrNotReady
	}
	if startOutcome.RejectionReason != "" {
		if actor.Present && actor.ActivityKind == "" && actor.RoomID == start.TargetRoomID && gatherActorAtGatherTarget(actor, start) {
			return nil
		}
		return domainmeeting.ErrNotReady
	}
	if startOutcome.Receipt.ActivityID == "" {
		if !allowNewStart {
			return domainmeeting.ErrNotReady
		}
		if err := dispatchGatherStart(ctx, owner, client, start); err != nil {
			return err
		}
		return domainmeeting.ErrNotReady
	}
	started := startOutcome.Receipt
	finish, err := gatherIntentWithSlot(start.Scope, worldGatherActor{coreID: start.ActorID, worldID: start.WorldActorID, target: start.TargetRoomID, attempt: start.Attempt}, domainmeeting.WorldGatherPhaseFinish, started, gatherTargetSlot(start))
	if err != nil {
		return err
	}
	finishIntent, finishOutcome, finishFound, err := owner.EventStore.FindTaskMeetingWorldGather(ctx, finish, owner.TaskReader, owner.AuthorizeRead)
	if err != nil {
		return err
	}
	if finishFound {
		finish = finishIntent
	}
	if finishFound && finishOutcome.Receipt.EventID != "" {
		if err := finishOutcome.ValidateFor(finishIntent); err != nil {
			return err
		}
		if !allowNewStart {
			return nil
		}
		return verifyGatherArrivalSnapshot(ctx, client, start, started)
	}
	if actor.ActivityKind == "move" {
		if actor.ActivityID != started.ActivityID || actor.TargetRoomID != started.TargetRoomID || !gatherActorTargetSlotMatches(actor.TargetSlotID, start) || actor.MoveRouteID != started.RouteID ||
			actor.HomeSceneSHA256 != started.SceneSHA256 || !actor.ActivityDueAt.Equal(started.DueAt) || actor.MovePhase != "in_transit" {
			return domainmeeting.ErrNotReady
		}
	} else if actor.ActivityKind != "" || actor.RoomID != started.TargetRoomID || !gatherActorAtGatherTarget(actor, start) || !finishFound {
		return domainmeeting.ErrNotReady
	}
	now := ownerWorldNow(owner)
	if now.Before(started.DueAt) {
		return domainmeeting.ErrNotReady
	}
	if !finishFound {
		finishIntent, _, err = owner.EventStore.PrepareTaskMeetingWorldGather(ctx, finish, owner.TaskReader, owner.AuthorizeRead, owner.AuthorizeGather)
		if err != nil {
			return err
		}
	}
	if err := authorizeTaskMeetingGatherEffect(ctx, owner, finishIntent); err != nil {
		return err
	}
	result, commandErr := client.Command(ctx, finishIntent.StableKey, worldread.HomeActionFinish, worldread.HomeActionPayload{ActorID: start.WorldActorID, ActivityID: started.ActivityID})
	if commandErr != nil {
		return commandErr
	}
	finishOutcome, err = verifyGatherReceipt(ctx, client, finishIntent, result, "life.home.move.arrived", started)
	if err != nil {
		return err
	}
	if err := owner.EventStore.RecordTaskMeetingWorldGatherOutcome(ctx, finishIntent, finishOutcome, owner.TaskReader, owner.AuthorizeRead, owner.AuthorizeGather); err != nil {
		return err
	}
	return verifyGatherArrivalSnapshot(ctx, client, start, started)
}

func requiresUnseatedGatherTarget(intent domainmeeting.WorldGatherCommandIntent) bool {
	return len(intent.Scope.SeatAssignments) > 0 && gatherTargetSlot(intent) == ""
}

func gatherActorAtGatherTarget(actor worldread.Actor, intent domainmeeting.WorldGatherCommandIntent) bool {
	if requiresUnseatedGatherTarget(intent) {
		return actor.SlotID == ""
	}
	return gatherTargetSlot(intent) == "" || actor.SlotID == gatherTargetSlot(intent)
}

func gatherActorTargetSlotMatches(targetSlot string, intent domainmeeting.WorldGatherCommandIntent) bool {
	if requiresUnseatedGatherTarget(intent) {
		return targetSlot == ""
	}
	return gatherTargetSlot(intent) == "" || targetSlot == gatherTargetSlot(intent)
}

func ownerWorldNow(owner *WorldPresenceOwner) time.Time {
	if owner != nil && owner.Now != nil {
		return owner.Now().UTC()
	}
	return time.Now().UTC()
}

func dispatchGatherStart(ctx context.Context, owner *WorldPresenceOwner, client TaskMeetingWorldGatherClient, intent domainmeeting.WorldGatherCommandIntent) error {
	if err := authorizeTaskMeetingGatherEffect(ctx, owner, intent); err != nil {
		return err
	}
	result, commandErr := client.Command(ctx, intent.StableKey, worldread.HomeActionMove, worldread.HomeActionPayload{ActorID: intent.WorldActorID, RoomID: intent.TargetRoomID, SlotID: gatherTargetSlot(intent)})
	_, err := recordGatherStart(ctx, owner, client, intent, result, commandErr)
	return err
}

func recordGatherStart(ctx context.Context, owner *WorldPresenceOwner, client TaskMeetingWorldGatherClient, intent domainmeeting.WorldGatherCommandIntent, result worldread.CommandResult, commandErr error) (domainmeeting.WorldGatherCommandOutcome, error) {
	var outcome domainmeeting.WorldGatherCommandOutcome
	if errors.Is(commandErr, worldread.ErrCommandRejected) && result.Receipt.Status == "rejected" {
		outcome = domainmeeting.WorldGatherCommandOutcome{StableKey: intent.StableKey, Phase: intent.Phase, RejectionReason: result.Receipt.Reason, RejectedStateSeq: result.Receipt.StateSeq,
			Receipt: domainmeeting.WorldGatherCommandReceipt{ReceiptID: result.Receipt.ReceiptID}}
	} else {
		if commandErr != nil {
			return outcome, commandErr
		}
		var err error
		outcome, err = verifyGatherReceipt(ctx, client, intent, result, "life.home.move.started", domainmeeting.WorldGatherCommandReceipt{})
		if err != nil {
			return outcome, err
		}
	}
	err := owner.EventStore.RecordTaskMeetingWorldGatherOutcome(ctx, intent, outcome, owner.TaskReader, owner.AuthorizeRead, owner.AuthorizeGather)
	return outcome, err
}

func verifyGatherArrivalSnapshot(ctx context.Context, client TaskMeetingWorldGatherClient, start domainmeeting.WorldGatherCommandIntent, started domainmeeting.WorldGatherCommandReceipt) error {
	fresh, err := client.Snapshot(ctx)
	if err != nil {
		return err
	}
	arrived, ok := gatherActor(fresh, start.WorldActorID)
	if !ok || !arrived.Present || arrived.RoomID != start.TargetRoomID || (gatherTargetSlot(start) != "" && arrived.SlotID != gatherTargetSlot(start)) || arrived.ActivityKind == "move" || arrived.ActivityID == started.ActivityID {
		return domainmeeting.ErrNotReady
	}
	return nil
}

func verifyGatherReceipt(ctx context.Context, client TaskMeetingWorldGatherClient, intent domainmeeting.WorldGatherCommandIntent, result worldread.CommandResult, expectedKind string, started domainmeeting.WorldGatherCommandReceipt) (domainmeeting.WorldGatherCommandOutcome, error) {
	receipt := result.Receipt
	if receipt.Status != "committed" || receipt.ReceiptID == "" || receipt.TransactionID == "" || receipt.FirstSeq == 0 || receipt.LastSeq < receipt.FirstSeq || receipt.StateSeq < receipt.LastSeq || len(receipt.EventIDs) == 0 {
		return domainmeeting.WorldGatherCommandOutcome{}, errors.New("WORLD gather command did not return a committed bounded receipt")
	}
	batch, err := client.Events(ctx, receipt.FirstSeq-1)
	if err != nil {
		return domainmeeting.WorldGatherCommandOutcome{}, err
	}
	if batch.NextSeq < receipt.LastSeq {
		return domainmeeting.WorldGatherCommandOutcome{}, errors.New("WORLD gather receipt events are incomplete")
	}
	wanted := make(map[string]struct{}, len(receipt.EventIDs))
	for _, id := range receipt.EventIDs {
		wanted[id] = struct{}{}
	}
	var selected *worldread.Event
	found := make(map[string]struct{}, len(wanted))
	for index := range batch.Events {
		event := &batch.Events[index]
		if _, ok := wanted[event.EventID]; !ok {
			continue
		}
		if event.TransactionID != receipt.TransactionID || event.Kind != expectedKind || event.Seq < receipt.FirstSeq || event.Seq > receipt.LastSeq {
			return domainmeeting.WorldGatherCommandOutcome{}, errors.New("WORLD gather Event does not match its exact receipt")
		}
		var eventFields map[string]json.RawMessage
		if json.Unmarshal(event.Payload, &eventFields) != nil {
			return domainmeeting.WorldGatherCommandOutcome{}, errors.New("WORLD gather Event payload is invalid")
		}
		var eventActor, eventActivity string
		if json.Unmarshal(eventFields["actor_id"], &eventActor) != nil || eventActor != intent.WorldActorID ||
			json.Unmarshal(eventFields["activity_id"], &eventActivity) != nil || (selected != nil && eventActivity != stringField(selected.Payload, "activity_id")) {
			return domainmeeting.WorldGatherCommandOutcome{}, errors.New("WORLD gather receipt Event actor or activity does not match exact intent")
		}
		found[event.EventID] = struct{}{}
		selected = event
	}
	if selected == nil || len(found) != len(wanted) {
		return domainmeeting.WorldGatherCommandOutcome{}, errors.New("WORLD gather receipt EventIDs are not present in the authenticated event page")
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(selected.Payload, &fields) != nil {
		return domainmeeting.WorldGatherCommandOutcome{}, errors.New("WORLD gather lifecycle payload is invalid")
	}
	var actorID, activityID, target, room, route, scene, slot string
	if json.Unmarshal(fields["actor_id"], &actorID) != nil || actorID != intent.WorldActorID || json.Unmarshal(fields["activity_id"], &activityID) != nil {
		return domainmeeting.WorldGatherCommandOutcome{}, errors.New("WORLD gather lifecycle event does not match the exact actor and activity")
	}
	_ = json.Unmarshal(fields["target_room_id"], &target)
	_ = json.Unmarshal(fields["room_id"], &room)
	_ = json.Unmarshal(fields["route_id"], &route)
	_ = json.Unmarshal(fields["scene_sha256"], &scene)
	_ = json.Unmarshal(fields["slot_id"], &slot)
	var due time.Time
	_ = json.Unmarshal(fields["due_at"], &due)
	outcome := domainmeeting.WorldGatherCommandOutcome{StableKey: intent.StableKey, Phase: intent.Phase,
		Receipt: domainmeeting.WorldGatherCommandReceipt{ReceiptID: receipt.ReceiptID, EventID: selected.EventID, EventSeq: selected.Seq,
			ActivityID: activityID, RouteID: route, SceneSHA256: scene, TargetRoomID: target, DueAt: due.UTC()}}
	if intent.Phase == domainmeeting.WorldGatherPhaseStart && (activityID == "" || target != intent.TargetRoomID || slot != gatherTargetSlot(intent) || route == "" || scene == "" || due.IsZero() || selected.RecordedAt.IsZero()) {
		return domainmeeting.WorldGatherCommandOutcome{}, errors.New("WORLD move start event omitted verified lifecycle bindings")
	}
	if intent.Phase == domainmeeting.WorldGatherPhaseFinish {
		if activityID != started.ActivityID || (target != "" && target != started.TargetRoomID) || (room != "" && room != started.TargetRoomID) ||
			(route != "" && route != started.RouteID) || (scene != "" && scene != started.SceneSHA256) || (!due.IsZero() && !due.Equal(started.DueAt)) {
			return domainmeeting.WorldGatherCommandOutcome{}, errors.New("WORLD move arrival event differs from its exact started activity")
		}
		outcome.Receipt.RouteID, outcome.Receipt.SceneSHA256 = started.RouteID, started.SceneSHA256
		outcome.Receipt.TargetRoomID, outcome.Receipt.DueAt = started.TargetRoomID, started.DueAt
	}
	if err := outcome.ValidateFor(intent); err != nil {
		return domainmeeting.WorldGatherCommandOutcome{}, err
	}
	return outcome, nil
}

func stringField(payload json.RawMessage, name string) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil {
		return ""
	}
	var value string
	_ = json.Unmarshal(fields[name], &value)
	return value
}

func gatherActor(snapshot worldread.Snapshot, actorID string) (worldread.Actor, bool) {
	for _, actor := range snapshot.Actors {
		if actor.ActorID == actorID {
			return actor, true
		}
	}
	return worldread.Actor{}, false
}

func authorizeTaskMeetingGatherEffect(ctx context.Context, owner *WorldPresenceOwner, intent domainmeeting.WorldGatherCommandIntent) error {
	if owner == nil || owner.TaskReader == nil || owner.AuthorizeRead == nil || owner.AuthorizeGather == nil {
		return appmeeting.ErrUnavailable
	}
	task, run, shared, err := owner.TaskReader.GetTaskMeetingInvocationState(ctx, intent.Scope.TaskID, intent.Scope.RunID, owner.AuthorizeRead)
	if err != nil {
		return err
	}
	if task.TaskID != intent.Scope.TaskID || run.RunID != intent.Scope.RunID || run.TaskID != task.TaskID || run.Status != "running" {
		return appmeeting.ErrUnavailable
	}
	return owner.AuthorizeGather(ctx, task, run, shared, intent)
}
