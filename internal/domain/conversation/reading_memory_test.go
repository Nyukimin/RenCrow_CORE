package conversation

import (
	"testing"
	"time"
)

func TestReadingMemoryIdentityAndMessagePreserveReaderAndSource(t *testing.T) {
	record := ReadingMemoryRecord{
		ReaderAgent: SpeakerAka, WorkID: "work-1", Title: "The Garden", EditionID: "edition-2", UnitID: "chapter-3",
		SourceRef: "page:12", SourceKind: "print", TextObservation: "The gate is left open.",
		FigureObservation: "The figure shows a broken hinge.", Reflection: "I wonder who opened it.", RecordedAt: time.Date(2026, 12, 5, 1, 2, 3, 0, time.UTC),
	}
	sessionA, threadA, identityA, err := ReadingMemoryIdentity("owner-a", record)
	if err != nil {
		t.Fatal(err)
	}
	sessionReplay, threadReplay, identityReplay, err := ReadingMemoryIdentity("owner-a", record)
	if err != nil || sessionA != sessionReplay || threadA != threadReplay || identityA != identityReplay {
		t.Fatalf("identity replay=(%q,%q,%q,%v), want stable (%q,%q,%q)", sessionReplay, threadReplay, identityReplay, err, sessionA, threadA, identityA)
	}
	sessionOtherOwner, threadOtherOwner, _, err := ReadingMemoryIdentity("owner-b", record)
	if err != nil || sessionOtherOwner == sessionA || threadOtherOwner == threadA {
		t.Fatalf("owner-scoped identities collide: other=(%q,%q) err=%v", sessionOtherOwner, threadOtherOwner, err)
	}
	message, err := ReadingMemoryMessage(record, identityA)
	if err != nil {
		t.Fatal(err)
	}
	if message.Speaker != SpeakerAka || message.Meta["reader_agent"] != "aka" || message.Meta["source_ref"] != "page:12" {
		t.Fatalf("reader/source attribution was lost: %+v", message)
	}
	if message.Msg == "" || message.Meta["reading_memory_id"] != identityA {
		t.Fatalf("structured record identity missing: %+v", message)
	}
}

func TestReadingMemoryAcceptsEightAgentsAndRejectsLegacyAliases(t *testing.T) {
	for _, agent := range AgentLabelNames() {
		record := ReadingMemoryRecord{ReaderAgent: Speaker(agent), WorkID: "w", Title: "t", EditionID: "e", UnitID: "u", Reflection: "note", RecordedAt: time.Unix(1, 0)}
		if err := record.Validate(); err != nil {
			t.Errorf("canonical reader %q rejected: %v", agent, err)
		}
	}
	for _, reader := range []Speaker{"heavy", "wild", "unknown"} {
		record := ReadingMemoryRecord{ReaderAgent: reader, WorkID: "w", Title: "t", EditionID: "e", UnitID: "u", Reflection: "note", RecordedAt: time.Unix(1, 0)}
		if err := record.Validate(); err == nil {
			t.Errorf("non-canonical reader %q was accepted", reader)
		}
	}
}
