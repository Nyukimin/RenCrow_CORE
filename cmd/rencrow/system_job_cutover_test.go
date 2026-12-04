package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/adapter/viewer"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/agentroutine"
	"github.com/Nyukimin/RenCrow_CORE/internal/infrastructure/systemjobcli"
)

func TestSystemJobCutoverStartsAtNextOccurrenceAndRetainsPendingTask(t *testing.T) {
	store, err := agentroutine.Open(filepath.Join(t.TempDir(), "routine.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	const actor = "midori"
	job := systemjobcli.JobLyricsCollector
	seconds := int64(300)
	released := false
	r := &agentRoutineRuntime{store: store, systemJobReleased: func(context.Context, string) (bool, error) { return released, nil },
		systemJobsReader: configuredSystemJobsReaderStub{snapshot: viewer.SystemJobsSnapshot{Records: []viewer.SystemJobRecord{
			{Label: job, SourceID: "system_launch_daemons", Domain: "system", ConfiguredActorID: actor, DefinitionState: "observed", Schedule: viewer.SystemJobSchedule{Kind: "interval", IntervalSeconds: &seconds}},
		}}},
	}
	at := time.Date(2026, 12, 4, 12, 0, 1, 0, time.UTC)
	check := func(now time.Time, wantDue bool) agentroutine.SystemJobCheckpoint {
		t.Helper()
		cp, due, err := r.systemJobDueCheckpoint(context.Background(), actor, job, now)
		if due != wantDue || err != nil {
			t.Fatalf("at %s due=%t err=%v; checkpoint=%+v", now, due, err, cp)
		}
		return cp
	}
	if blocked := check(at, false); blocked.TaskID != "" || blocked.Revision != 0 {
		t.Fatalf("native owner generated checkpoint: %+v", blocked)
	}
	released = true
	if baseline := check(at, false); baseline.State != agentroutine.SystemJobCheckpointBaseline || baseline.TaskID != "" {
		t.Fatalf("migration replayed prior slot: %+v", baseline)
	}
	check(at.Add(time.Minute), false)
	planned := check(at.Add(5*time.Minute), true)
	if planned.TaskID.Validate() != nil || planned.State != agentroutine.SystemJobCheckpointPlanned {
		t.Fatalf("invalid due checkpoint: %+v", planned)
	}
	if pending := check(at.Add(10*time.Minute), true); pending.TaskID != planned.TaskID || pending.OccurrenceKey != planned.OccurrenceKey {
		t.Fatalf("lost outstanding slot: %+v", pending)
	}
	released = false
	check(at.Add(10*time.Minute), false)
}
