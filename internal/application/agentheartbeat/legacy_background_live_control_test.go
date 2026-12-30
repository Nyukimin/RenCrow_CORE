package agentheartbeat

import (
	"context"
	"testing"
)

func TestLiveControlLegacyBackgroundPreservesOpaqueDebtAndRejectsNewWork(t *testing.T) {
	ctx := context.Background()
	s := New([]string{"a", "b"}, Sources{}, nil)
	installTestControl(t, s, nil)
	opaque, found, err := s.TryAcquireBackground(ctx, "a")
	if err != nil || !found {
		t.Fatalf("opaque admission: %v, %t", err, found)
	}
	checkpoint, stop, found, err := s.TryAcquireCheckpointedBackground(ctx, "b")
	if err != nil || !found {
		opaque()
		t.Fatalf("checkpoint admission: %v, %t", err, found)
	}
	defer checkpoint()
	defer opaque()
	state, err := s.ApplyLiveControl(ctx, LiveControlCommand{ExpectedRevision: 0, RequestID: "legacy-drain-1", AutonomousDrain: boolValue(true)})
	if err != nil || state.AutonomousDrained {
		t.Fatalf("false drained status: %+v %v", state, err)
	}
	select {
	case <-stop:
	default:
		t.Fatal("checkpoint owner did not receive cooperative stop")
	}
	if statusActor(t, s, "a").CooperativeStopRequested {
		t.Fatal("opaque owner was preempted")
	}
	checkpoint()
	if s.LiveControlSnapshot().AutonomousDrained {
		t.Fatal("opaque autonomous debt was ignored")
	}
	_, found, err = s.TryAcquireBackground(ctx, "b")
	if err != nil || found {
		t.Fatalf("new legacy admission during drain: %t %v", found, err)
	}
	opaque()
	if !s.LiveControlSnapshot().AutonomousDrained {
		t.Fatal("debt not cleared")
	}
	_, err = s.ApplyLiveControl(ctx, LiveControlCommand{ExpectedRevision: 1, RequestID: "legacy-drain-off", AutonomousDrain: boolValue(false)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = ownerSet(s, 2, "legacy-a-off", "a", false)
	if err != nil {
		t.Fatal(err)
	}
	_, _, found, err = s.TryAcquireCheckpointedBackground(ctx, "a")
	if err != nil || found {
		t.Fatalf("new legacy admission on OFF actor: %t %v", found, err)
	}
	_, err = ownerSet(s, 3, "legacy-a-on", "a", true)
	if err != nil {
		t.Fatal(err)
	}
	release, found, err := s.TryAcquireBackground(ctx, "a")
	if err != nil || !found {
		t.Fatalf("owner ON did not resume: %t %v", found, err)
	}
	release()
}
