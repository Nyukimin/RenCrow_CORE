package agentheartbeat

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestBoardThreadOwnerPolicyExplicitDurableCASAndDefault(t *testing.T) {
	ctx := context.Background()
	capable := map[string]bool{"shiro": true}
	s := New([]string{"shiro", "mio"}, Sources{BoardBatchActors: capable}, nil)
	capable["mio"] = true // caller mutation cannot confer capability
	var persisted LiveControlState
	if err := s.InstallLiveControl(NewLiveControlState(), func(v LiveControlState) error { persisted = v; return nil }); err != nil {
		t.Fatal(err)
	}
	if s.BoardThreadSlots("shiro") != 1 || s.BoardThreadSlots("mio") != 1 {
		t.Fatal("unsafe default")
	}
	one, two, three := 1, 2, 3
	for _, cmd := range []LiveControlCommand{
		{ExpectedRevision: 0, RequestID: "invalid-legacy", AgentID: "mio", BoardThreadSlots: &two},
		{ExpectedRevision: 0, RequestID: "invalid-limit", AgentID: "shiro", BoardThreadSlots: &three},
		{ExpectedRevision: 0, RequestID: "invalid-no-actor", BoardThreadSlots: &two},
	} {
		if _, err := s.ApplyLiveControl(ctx, cmd); !errors.Is(err, ErrLiveControlInvalid) {
			t.Fatalf("invalid owner policy accepted: %v", err)
		}
	}
	cmd := LiveControlCommand{ExpectedRevision: 0, RequestID: "enable-board-slots", AgentID: "shiro", BoardThreadSlots: &two}
	state, err := s.ApplyLiveControl(ctx, cmd)
	if err != nil || state.Revision != 1 || s.BoardThreadSlots("shiro") != 2 || persisted.BoardThreadSlots["shiro"] != 2 {
		t.Fatalf("owner intent not committed: %v", err)
	}
	if _, err = s.ApplyLiveControl(ctx, cmd); err != nil {
		t.Fatalf("exact idempotent replay failed: %v", err)
	}
	cmd.RequestID = "stale-revision"
	if _, err = s.ApplyLiveControl(ctx, cmd); !errors.Is(err, ErrLiveControlConflict) {
		t.Fatal("stale revision accepted")
	}
	// Owner disable remains allowed and removes the field from the durable JSON,
	// so declining the opt-in is backwards compatible with older readers.
	state, err = s.ApplyLiveControl(ctx, LiveControlCommand{ExpectedRevision: 1, RequestID: "serial-again", AgentID: "shiro", BoardThreadSlots: &one})
	if err != nil || state.Revision != 2 || s.BoardThreadSlots("shiro") != 1 {
		t.Fatal("serial mode not restored")
	}
	b, err := json.Marshal(persisted)
	if err != nil || strings.Contains(string(b), "board_thread_slots") {
		t.Fatal("default policy wrote unexpected durable field")
	}
}

func TestBoardThreadOwnerPolicyPersistenceFailureDoesNotModifyPriorIntent(t *testing.T) {
	ctx := context.Background()
	s := New([]string{"shiro"}, Sources{BoardBatchActors: map[string]bool{"shiro": true}}, nil)
	fail := false
	if err := s.InstallLiveControl(NewLiveControlState(), func(v LiveControlState) error {
		if fail {
			return errors.New("disk failure")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	two, one := 2, 1
	if _, err := s.ApplyLiveControl(ctx, LiveControlCommand{ExpectedRevision: 0, RequestID: "set-two", AgentID: "shiro", BoardThreadSlots: &two}); err != nil {
		t.Fatal(err)
	}
	fail = true
	if _, err := s.ApplyLiveControl(ctx, LiveControlCommand{ExpectedRevision: 1, RequestID: "failed-one", AgentID: "shiro", BoardThreadSlots: &one}); err == nil || s.BoardThreadSlots("shiro") != 2 {
		t.Fatal("failed persistence changed in-memory original")
	}
}

func TestBoardBatchCapabilitiesInstalledOnceAfterSchedulerBeforeBootStart(t *testing.T) {
	ctx := context.Background()
	s := New([]string{"shiro", "mio"}, Sources{}, nil)
	if err := s.InstallLiveControl(NewLiveControlState(), func(LiveControlState) error { return nil }); err != nil {
		t.Fatal(err)
	}
	two := 2
	if _, err := s.ApplyLiveControl(ctx, LiveControlCommand{ExpectedRevision: 0, RequestID: "before-responder-boot", AgentID: "shiro", BoardThreadSlots: &two}); !errors.Is(err, ErrLiveControlInvalid) {
		t.Fatal("enabled before BOARD boot capability proof")
	}
	caps := map[string]bool{"shiro": true}
	if err := s.InstallBoardBatchCapabilities(caps); err != nil {
		t.Fatal(err)
	}
	caps["mio"] = true
	if err := s.InstallBoardBatchCapabilities(map[string]bool{"mio": true}); !errors.Is(err, ErrLiveControlUnavailable) {
		t.Fatal("capability reinstall allowed")
	}
	if _, err := s.ApplyLiveControl(ctx, LiveControlCommand{ExpectedRevision: 0, RequestID: "after-responder-boot", AgentID: "shiro", BoardThreadSlots: &two}); err != nil || s.BoardThreadSlots("shiro") != 2 {
		t.Fatal("correct startup-ordered capability not admitted")
	}
	if s.BoardThreadSlots("mio") != 1 {
		t.Fatal("mutated caller map expanded authority")
	}
}
