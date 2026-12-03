package main

import (
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/taskcenter"
	"github.com/Nyukimin/RenCrow_CORE/internal/domain/tool"
	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestProjectHeartbeatDailyEventsUsesLatestCanonicalOutcome(t *testing.T) {
	base := heartbeatUnknownRoutineObservation(heartbeatXBookmarksDefinitionID,
		runtimeDailyAxis(taskcenter.DailyConfiguredConfigured, "config.heartbeat.x_bookmarks", ""),
		runtimeDailyAxis(taskcenter.DailyEffectiveEnabled, "config.heartbeat.x_bookmarks", ""),
		6*time.Hour, "config.heartbeat.x_bookmarks", "config.heartbeat.x_bookmarks")
	older := modulecore.NewRootEventEnvelope("orchestrator", "heartbeat.x_bookmarks.error", time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC), map[string]any{"content": "failed"})
	newer := modulecore.NewRootEventEnvelope("orchestrator", "heartbeat.x_bookmarks.completed", time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC), map[string]any{"content": "completed"})
	got := projectHeartbeatDailyEvents([]taskcenter.DailyObservation{base}, []modulecore.EventEnvelope{newer, older})[0]
	if got.Observed.State != taskcenter.DailyObservedAvailable || got.LatestEvidence.LastResult.Value == nil || *got.LatestEvidence.LastResult.Value != taskcenter.DailyOutcomeSuccess {
		t.Fatalf("canonical success was not projected: %#v", got)
	}
	if got.LatestEvidence.LastSuccessAt.State != taskcenter.DailyValueKnown || len(got.Occurrences) != 1 || got.Occurrences[0].State != taskcenter.DailyOccurrenceSucceeded {
		t.Fatalf("canonical success evidence = %#v", got)
	}
	if got.NativeRefs[0].DataScope != tool.DataScopePublic || got.NativeRefs[0].Reference != string(newer.EventID) {
		t.Fatalf("canonical event ref = %#v", got.NativeRefs)
	}
}

func TestProjectHeartbeatDailyEventsKeepsDeferredUnknown(t *testing.T) {
	base := heartbeatUnknownRoutineObservation(heartbeatGmailDefinitionID,
		runtimeDailyAxis(taskcenter.DailyConfiguredConfigured, "config.heartbeat.gmail", ""),
		runtimeDailyAxis(taskcenter.DailyEffectiveEnabled, "config.heartbeat.gmail", ""),
		30*time.Minute, "config.heartbeat.gmail", "config.heartbeat.gmail")
	event := modulecore.NewRootEventEnvelope("orchestrator", "heartbeat.gmail.deferred", time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC), map[string]any{"content": "deferred"})
	got := projectHeartbeatDailyEvents([]taskcenter.DailyObservation{base}, []modulecore.EventEnvelope{event})[0]
	if got.Observed.State != taskcenter.DailyObservedAvailable || got.LatestEvidence.LastResult.State != taskcenter.DailyValueUnknown || got.LatestEvidence.LastResult.Value != nil {
		t.Fatalf("deferred outcome was misrepresented: %#v", got.LatestEvidence)
	}
	if got.LatestEvidence.LastSuccessAt.State != taskcenter.DailyValueUnknown || got.Occurrences[0].State != taskcenter.DailyOccurrenceUnknown {
		t.Fatalf("deferred evidence was treated as success: %#v", got)
	}
	if got.LatestEvidence.LastResult.ReasonCode != "execution_deferred" {
		t.Fatalf("deferred reason=%q, want execution_deferred", got.LatestEvidence.LastResult.ReasonCode)
	}
}

func TestProjectHeartbeatDailyEventsKeepsDiaryBackfillAndAtlasFailure(t *testing.T) {
	definitions := []struct {
		id       string
		typeName string
		content  string
		want     taskcenter.DailyOutcome
	}{
		{heartbeatGmailDefinitionID, "heartbeat.gmail.diary_backfill.partial", "processed=2 blocked=1", taskcenter.DailyOutcomePartial},
		{heartbeatAtlasDefinitionID, "atlas.maturation.completed", "eligible=1 attempted=1 completed=0 failed=1", taskcenter.DailyOutcomeFailure},
	}
	observations := make([]taskcenter.DailyObservation, 0, len(definitions))
	events := make([]modulecore.EventEnvelope, 0, len(definitions))
	for index, definition := range definitions {
		observations = append(observations, heartbeatUnknownRoutineObservation(definition.id,
			runtimeDailyAxis(taskcenter.DailyConfiguredConfigured, "config", ""), runtimeDailyAxis(taskcenter.DailyEffectiveEnabled, "config", ""), time.Hour, "config", "config"))
		events = append(events, modulecore.NewRootEventEnvelope("orchestrator", definition.typeName, time.Date(2026, 12, 3, index+3, 0, 0, 0, time.UTC), map[string]any{"content": definition.content}))
	}
	got := projectHeartbeatDailyEvents(observations, events)
	for index, definition := range definitions {
		if got[index].LatestEvidence.LastResult.Value == nil || *got[index].LatestEvidence.LastResult.Value != definition.want {
			t.Fatalf("%s outcome=%#v, want %q", definition.id, got[index].LatestEvidence.LastResult, definition.want)
		}
	}
}

func TestProjectHeartbeatDailyEventsRetainsPreviousSuccessAfterFailure(t *testing.T) {
	base := heartbeatUnknownRoutineObservation(heartbeatAtlasDefinitionID,
		runtimeDailyAxis(taskcenter.DailyConfiguredConfigured, "config", ""), runtimeDailyAxis(taskcenter.DailyEffectiveEnabled, "config", ""), time.Hour, "config", "config")
	success := modulecore.NewRootEventEnvelope("orchestrator", "atlas.maturation.completed", time.Date(2026, 12, 3, 1, 0, 0, 0, time.UTC), map[string]any{"content": "eligible=1 attempted=1 completed=1 failed=0"})
	failure := modulecore.NewRootEventEnvelope("orchestrator", "atlas.maturation.error", time.Date(2026, 12, 3, 2, 0, 0, 0, time.UTC), map[string]any{"content": "owner failure"})
	got := projectHeartbeatDailyEvents([]taskcenter.DailyObservation{base}, []modulecore.EventEnvelope{failure, success})[0]
	if got.LatestEvidence.LastResult.Value == nil || *got.LatestEvidence.LastResult.Value != taskcenter.DailyOutcomeFailure || got.LatestEvidence.LastSuccessAt.State != taskcenter.DailyValueKnown || !got.LatestEvidence.LastSuccessAt.Value.Equal(success.OccurredAt) {
		t.Fatalf("latest failure lost previous success: %#v", got.LatestEvidence)
	}
}
