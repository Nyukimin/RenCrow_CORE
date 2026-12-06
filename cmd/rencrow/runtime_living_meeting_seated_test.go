package main

import (
	"testing"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/worldread"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/taskmeeting"
)

func TestRuntimeLivingMeetingSeatedRequestMatchesExactAssignments(t *testing.T) {
	assignments := []taskmeeting.WorldSeatAssignment{{ActorID: "shiro", SlotID: "meeting-sofa-left"}, {ActorID: "mio", SlotID: "meeting-chaise"}}
	valid := map[string]string{"shiro": "meeting-sofa-left", "mio": "meeting-chaise"}
	if !runtimeLivingMeetingSeatedRequestMatchesAssignments(valid, assignments) {
		t.Fatal("exact participant-to-seat map was rejected")
	}
	for name, seats := range map[string]map[string]string{
		"missing actor": {"shiro": "meeting-sofa-left"},
		"wrong seat":    {"shiro": "meeting-sofa-left", "mio": "meeting-sofa-right"},
		"extra actor":   {"shiro": "meeting-sofa-left", "mio": "meeting-chaise", "visitor": "meeting-sofa-right"},
	} {
		t.Run(name, func(t *testing.T) {
			if runtimeLivingMeetingSeatedRequestMatchesAssignments(seats, assignments) {
				t.Fatal("non-canonical participant-to-seat map was accepted")
			}
		})
	}
}

func TestRuntimeLivingMeetingSnapshotRequiresCanonicalIdlePhysicalSeats(t *testing.T) {
	declaration := taskmeeting.TaskMeetingDeclaration{Rooms: taskmeeting.RoomRefs{Living: "world-room:living"}, WorldActorBindings: []taskmeeting.WorldActorBinding{
		{CoreActorID: "mio", WorldActorID: "world-mio"}, {CoreActorID: "shiro", WorldActorID: "world-shiro"},
	}}
	meeting := taskmeeting.Meeting{WorldActorBindings: declaration.WorldActorBindings,
		WorldSeatAssignments: []taskmeeting.WorldSeatAssignment{{ActorID: "mio", SlotID: "meeting-sofa-left"}, {ActorID: "shiro", SlotID: "meeting-chaise"}}}
	seats := map[string]string{"mio": "meeting-sofa-left", "shiro": "meeting-chaise"}
	actors := []worldread.Actor{
		{ActorID: "world-mio", Present: true, RoomID: declaration.Rooms.Living, SlotID: "meeting-sofa-left"},
		{ActorID: "world-shiro", Present: true, RoomID: declaration.Rooms.Living, SlotID: "meeting-chaise"},
	}
	if !runtimeLivingMeetingSnapshotHasCanonicalSeats(actors, declaration, meeting, seats) {
		t.Fatal("canonical live physical seats were rejected")
	}
	for name, change := range map[string]func([]worldread.Actor){
		"wrong WORLD mapping": func(actors []worldread.Actor) { actors[0].ActorID = "mio" },
		"wrong room":          func(actors []worldread.Actor) { actors[0].RoomID = "world-room:hall" },
		"wrong physical seat": func(actors []worldread.Actor) { actors[0].SlotID = "meeting-sofa-right" },
		"active movement":     func(actors []worldread.Actor) { actors[0].ActivityID = "move-mio" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := append([]worldread.Actor(nil), actors...)
			change(changed)
			if runtimeLivingMeetingSnapshotHasCanonicalSeats(changed, declaration, meeting, seats) {
				t.Fatal("non-canonical live seating snapshot was accepted")
			}
		})
	}
}
