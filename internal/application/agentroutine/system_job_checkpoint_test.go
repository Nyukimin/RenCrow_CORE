package agentroutine

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	modulecore "github.com/Nyukimin/RenCrow_CORE/modules/core"
)

func TestSystemJobCheckpointPersistsOccurrenceAndFencesTransitions(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "routine.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	key := time.Date(2026, 12, 4, 4, 10, 0, 0, time.UTC).Format(time.RFC3339)
	checkpoint := SystemJobCheckpoint{ActorID: "mio", JobLabel: "com.rencrow.lyrics-collector", OccurrenceKey: key, State: SystemJobCheckpointBaseline}
	checkpoint, err = store.SaveSystemJobCheckpoint(ctx, checkpoint, 0)
	if err != nil || checkpoint.Revision != 1 {
		t.Fatalf("save baseline = %+v, %v", checkpoint, err)
	}
	loaded, found, err := store.LoadSystemJobCheckpoint(ctx, "mio", checkpoint.JobLabel)
	if err != nil || !found || loaded != checkpoint {
		t.Fatalf("load baseline = %+v, found=%t, err=%v", loaded, found, err)
	}
	if _, err := store.SaveSystemJobCheckpoint(ctx, checkpoint, 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale checkpoint save = %v, want ErrConflict", err)
	}
	planned := SystemJobCheckpoint{ActorID: checkpoint.ActorID, JobLabel: checkpoint.JobLabel,
		OccurrenceKey: time.Date(2026, 12, 4, 4, 15, 0, 0, time.UTC).Format(time.RFC3339),
		State:         SystemJobCheckpointPlanned, TaskID: modulecore.NewTaskID()}
	planned, err = store.SaveSystemJobCheckpoint(ctx, planned, checkpoint.Revision)
	if err != nil {
		t.Fatalf("save planned occurrence: %v", err)
	}
	prepared := planned
	prepared.State, prepared.RunID = SystemJobCheckpointPrepared, modulecore.NewRunID()
	prepared, err = store.SaveSystemJobCheckpoint(ctx, prepared, planned.Revision)
	if err != nil {
		t.Fatalf("save prepared occurrence: %v", err)
	}
	running := prepared
	running.State = SystemJobCheckpointRunning
	running, err = store.SaveSystemJobCheckpoint(ctx, running, prepared.Revision)
	if err != nil {
		t.Fatalf("save running occurrence: %v", err)
	}
	unknown := running
	unknown.State = SystemJobCheckpointUnknown
	if _, err := store.SaveSystemJobCheckpoint(ctx, unknown, running.Revision); err != nil {
		t.Fatalf("close uncertain occurrence: %v", err)
	}
	if _, err := store.SaveSystemJobCheckpoint(ctx, planned, planned.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("replay stale planned occurrence = %v, want ErrConflict", err)
	}
}

func TestSystemJobCheckpointRejectsUnboundPreparedAndRunningStates(t *testing.T) {
	base := SystemJobCheckpoint{ActorID: "mio", JobLabel: "com.rencrow.log-rotate-guard",
		OccurrenceKey: time.Date(2026, 12, 4, 4, 10, 0, 0, time.UTC).Format(time.RFC3339)}
	for _, state := range []SystemJobCheckpointState{SystemJobCheckpointPrepared, SystemJobCheckpointRunning} {
		candidate := base
		candidate.State = state
		if err := validateSystemJobCheckpoint(candidate); !errors.Is(err, ErrInvalid) {
			t.Errorf("validate %s without canonical Task/Run = %v, want ErrInvalid", state, err)
		}
	}
	candidate := base
	candidate.State, candidate.TaskID = SystemJobCheckpointPlanned, modulecore.NewTaskID()
	if err := validateSystemJobCheckpoint(candidate); err != nil {
		t.Fatalf("validate preallocated planned Task: %v", err)
	}
}
