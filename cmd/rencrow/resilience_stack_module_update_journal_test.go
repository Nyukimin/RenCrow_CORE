package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

type bridgeRepo struct {
	state        resilienceStackState
	failTerminal bool
}

func (s *bridgeRepo) Load() (resilienceStackState, error) { return s.state, nil }
func (s *bridgeRepo) Save(v resilienceStackState) error {
	if s.failTerminal && v.ModuleUpdateJournal != nil && v.ModuleUpdateJournal.Active == nil {
		return errors.New("fixture atomic state save failed")
	}
	s.state = v
	return nil
}

type bridgeAuthority struct {
	mu       sync.Mutex
	manifest moduleupdate.Manifest
}

func (b *bridgeAuthority) Authorize(context.Context) error { return nil }
func (b *bridgeAuthority) TryLock(context.Context) (func(), error) {
	if !b.mu.TryLock() {
		return nil, moduleupdate.ErrBusy
	}
	return b.mu.Unlock, nil
}
func (b *bridgeAuthority) TrustedManifest(context.Context) (moduleupdate.Manifest, error) {
	return b.manifest, nil
}

type bridgeExecutor struct {
	t               *testing.T
	plan            resilienceStackPlan
	op              *fakeResilienceStackOperator
	reader          *fakePlannedWitnessReader
	repo            *bridgeRepo
	bindings        map[string]resilienceModuleBinding
	witnesses       map[string]moduleupdate.Witness
	fail            moduleupdate.Action
	actions         []moduleupdate.Step
	observedPlanned bool
	onApply         func(moduleupdate.Step)
	pid             int
}

func (e *bridgeExecutor) Observe(_ context.Context, _ moduleupdate.Manifest) (map[string]moduleupdate.Witness, error) {
	r := map[string]moduleupdate.Witness{}
	for k, w := range e.witnesses {
		r[k] = w
	}
	return r, nil
}
func (e *bridgeExecutor) ResolvePending(context.Context, moduleupdate.Plan, moduleupdate.Step) (moduleupdate.Outcome, error) {
	return moduleupdate.NotApplied, nil
}
func (e *bridgeExecutor) Apply(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) error {
	e.actions = append(e.actions, s)
	// The same atomic protected state must contain both the exact pending
	// action and the monitor intent BEFORE any launchd/binary effect.
	j, u := e.repo.state.ModuleUpdateJournal, e.repo.state.PlannedUpdate
	if j == nil || j.Active == nil || j.Active.Pending == nil || *j.Active.Pending != s || u == nil || u.OperationID != p.Request.OperationID {
		e.t.Fatal("effect preceded durable journal/monitor intent")
	}
	if e.onApply != nil {
		e.onApply(s)
	}
	if s.Action == e.fail {
		return errors.New("fixture exact action failed before effect")
	}
	if s.ServiceID == "" {
		// CommitNew/Old has no direct effect; CAS verifies execution again
		// and adopts new CORE baseline in the SAME terminal state write.
		if s.Action != moduleupdate.CommitNew && s.Action != moduleupdate.CommitOld {
			e.t.Fatal("unscoped fixture effect")
		}
		return nil
	}
	bind, ok := e.bindings[s.ServiceID]
	if !ok || bind.Label != "com.rencrow.core" {
		e.t.Fatalf("attempted non-target mutation %v", s)
	}
	w := e.witnesses[s.ServiceID]
	switch s.Action {
	case moduleupdate.Backup:
	case moduleupdate.Stop:
		w.Running = false
		w.Healthy = false
		w.PID = 0
		w.Epoch = ""
		e.op.states[bind.Label] = resilienceStackSnapshot{}
		portal := e.witnesses["portal"]
		portal.Healthy = false
		e.witnesses["portal"] = portal
		e.op.failReadiness = "com.rencrow.portal"
		// A monitor tick observing the stopped target must NOT start global
		// recovery. This fake invocation is read-only for active intent.
		r, err := reconcileResilienceStack(ctx, e.plan, 0, false, e.repo.state, e.op, e.repo)
		expectedAction := "planned-update"
		if s.Rollback && e.repo.state.PlannedUpdate.AbortRequired {
			expectedAction = "planned-update-recovery-required"
		}
		if err != nil || r.Action != expectedAction || !reflect.DeepEqual(r.DependentDegraded, []string{"com.rencrow.portal"}) || e.op.mutationCount() != 0 {
			e.t.Fatalf("target stop triggered monitor incident: %+v %v", r, err)
		}
		e.observedPlanned = true
	case moduleupdate.Install:
		w.Identity = p.Artifacts[s.ServiceID].Identity
	case moduleupdate.Restore:
		w.Identity = p.Baseline[s.ServiceID].Identity
	case moduleupdate.Start:
		e.pid++
		w.Running = true
		w.Healthy = true
		w.PID = e.pid
		w.Epoch = fmt.Sprintf("new-start-%d", e.pid)
		e.op.states[bind.Label] = resilienceStackSnapshot{Loaded: true, Running: true, PID: w.PID}
		portal := e.witnesses["portal"]
		portal.Healthy = true
		e.witnesses["portal"] = portal
		e.op.failReadiness = ""
	default:
		e.t.Fatalf("unknown fixture action %v", s)
	}
	e.witnesses[s.ServiceID] = w
	proc := resiliencePlannedProcess{PID: w.PID, ProcessIdentity: w.Epoch, Loaded: w.Running, Running: w.Running}
	e.reader.witnesses[bind.Label] = resiliencePlannedWitness{Process: proc, Version: w.Identity.Version, ArtifactSHA256: w.Identity.Digest, ExecutionIdentity: w.Identity.ExecutableID}
	return nil
}

func bridgeFixture(t *testing.T) (moduleupdate.Controller, *bridgeRepo, *bridgeExecutor, resilienceModuleJournalStore) {
	t.Helper()
	p := resilienceStackFixture(t)
	op := newFakeResilienceStackOperator(p, 42)
	read := &fakePlannedWitnessReader{op: op, witnesses: map[string]resiliencePlannedWitness{}}
	repo := &bridgeRepo{state: resilienceStackState{CorePID: 42}}
	manifest := moduleupdate.Manifest{Domain: "fixture-host", Services: map[string]moduleupdate.Service{}, Modules: map[string]moduleupdate.Module{}}
	bind := map[string]resilienceModuleBinding{}
	ids := map[string]string{}
	for _, s := range p.Services {
		switch s.Label {
		case "com.rencrow.core":
			ids[s.Label] = "core"
		case "com.rencrow.portal":
			ids[s.Label] = "portal"
		case "com.rencrow.redis":
			ids[s.Label] = "redis"
		case "com.rencrow.qdrant":
			ids[s.Label] = "qdrant"
		case "com.rencrow.llm-gateway":
			ids[s.Label] = "llm"
		case "com.rencrow.board-gateway.public":
			ids[s.Label] = "board"
		default:
			t.Fatal("fixture service missing")
		}
	}
	witnesses := map[string]moduleupdate.Witness{}
	for _, s := range p.Services {
		id := ids[s.Label]
		bind[id] = resilienceModuleBinding{Label: s.Label, Domain: s.Domain}
		m := moduleupdate.Service{ID: id, ModuleID: id, Domain: "fixture-domain"}
		for _, d := range s.Dependencies {
			m.DependsOn = append(m.DependsOn, ids[d])
			if ids[d] == "core" {
				m.ToleratesProviderRestart = append(m.ToleratesProviderRestart, "core")
			}
		}
		manifest.Services[id] = m
		identity := moduleupdate.Identity{Version: "v1", Digest: strings.Repeat("a", 64), ExecutableID: "old-" + id}
		next := moduleupdate.Identity{Version: "v2", Digest: strings.Repeat("b", 64), ExecutableID: "new-" + id}
		manifest.Modules[id] = moduleupdate.Module{ID: id, Services: []string{id}, Releases: map[string]moduleupdate.Release{"release-v2": {ID: "release-v2", Artifacts: map[string]moduleupdate.Artifact{id: {ServiceID: id, Identity: next}}}}}
		snap := op.states[s.Label]
		w := moduleupdate.Witness{Known: true, Running: true, Healthy: true, PID: snap.PID, Epoch: "old-start-" + id, Identity: identity}
		witnesses[id] = w
		read.witnesses[s.Label] = resiliencePlannedWitness{Process: resiliencePlannedProcess{PID: w.PID, ProcessIdentity: w.Epoch, Running: true, Loaded: true}, Version: identity.Version, ArtifactSHA256: identity.Digest, ExecutionIdentity: identity.ExecutableID}
	}
	store := resilienceModuleJournalStore{UID: 0, Plan: p, Manifest: manifest, Bindings: bind, Repository: repo, Operator: op, Witness: read, Now: time.Now}
	e := &bridgeExecutor{t: t, plan: p, op: op, repo: repo, bindings: bind, reader: read, witnesses: witnesses, pid: 80}
	ctrl := moduleupdate.Controller{Authority: &bridgeAuthority{manifest: manifest}, Store: store, Executor: e, Budget: time.Minute}
	return ctrl, repo, e, store
}
func TestResilienceStackModuleJournalEndToEndPlannedCoreUpdate(t *testing.T) {
	ctrl, repo, e, _ := bridgeFixture(t)
	old := e.witnesses["portal"]
	r, err := ctrl.Begin(context.Background(), moduleupdate.Request{OperationID: "op-core", ModuleID: "core", ReleaseID: "release-v2"})
	if err != nil || r.Phase != moduleupdate.Committed || repo.state.PlannedUpdate != nil || repo.state.CorePID != 81 || repo.state.LastPlannedUpdate.Outcome != plannedCommit || !e.observedPlanned || e.witnesses["portal"] != old {
		t.Fatalf("integrated normal update failed: phase=%v err=%v state=%+v", r.Phase, err, repo.state)
	}
	if repo.state.ModuleUpdateJournal.Active != nil || repo.state.ModuleUpdateJournal.Completed["op-core"].Phase != moduleupdate.Committed {
		t.Fatal("terminal journal and monitor baseline not atomic")
	}
	z, err := reconcileResilienceStack(context.Background(), e.plan, 0, false, repo.state, e.op, repo)
	if err != nil || z.Action != "noop" || e.op.mutationCount() != 0 {
		t.Fatalf("normal update triggered whole stack recovery: %+v %v", z, err)
	}
	n := len(e.actions)
	r, err = ctrl.Begin(context.Background(), moduleupdate.Request{OperationID: "op-core", ModuleID: "core", ReleaseID: "release-v2"})
	if err != nil || r.Phase != moduleupdate.Committed || len(e.actions) != n {
		t.Fatal("completed duplicate replayed")
	}
}
func TestResilienceStackModuleJournalTargetOnlyRollback(t *testing.T) {
	ctrl, repo, e, _ := bridgeFixture(t)
	req := moduleupdate.Request{OperationID: "op-rollback", ModuleID: "core", ReleaseID: "release-v2"}
	e.fail = moduleupdate.Install
	r, err := ctrl.Begin(context.Background(), req)
	if !errors.Is(err, moduleupdate.ErrRecovery) || r.Phase != moduleupdate.RecoveryRequired || repo.state.PlannedUpdate == nil || repo.state.ModuleUpdateJournal.Active.Pending == nil || repo.state.CorePID != 42 {
		t.Fatalf("failure lost protected recovery state: %+v %v", r, err)
	}
	e.fail = ""
	r, err = ctrl.Recover(context.Background(), req)
	if err != nil || r.Phase != moduleupdate.RolledBack || repo.state.PlannedUpdate != nil || repo.state.LastPlannedUpdate.Outcome != plannedRollback || repo.state.CorePID != 81 || e.witnesses["core"].Identity.Version != "v1" || e.op.mutationCount() != 0 {
		t.Fatalf("target rollback failed: %v %v %v", r.Phase, err, repo.state.CorePID)
	}
}
func TestResilienceStackModuleJournalTerminalSaveFailureAndMapping(t *testing.T) {
	ctrl, repo, e, store := bridgeFixture(t)
	repo.failTerminal = true
	r, err := ctrl.Begin(context.Background(), moduleupdate.Request{OperationID: "op-fail", ModuleID: "core", ReleaseID: "release-v2"})
	if err == nil || r.Phase != moduleupdate.RecoveryRequired || repo.state.CorePID != 42 || repo.state.PlannedUpdate == nil || repo.state.ModuleUpdateJournal.Active.Pending == nil {
		t.Fatal("failed terminal CAS dropped planned intent")
	}
	tampered := store
	tampered.Bindings = map[string]resilienceModuleBinding{}
	for k, v := range store.Bindings {
		tampered.Bindings[k] = v
	}
	tampered.Bindings["core"] = tampered.Bindings["portal"]
	if _, err = tampered.Load(context.Background()); err == nil {
		t.Fatal("tampered logical service mapping accepted")
	}
	store.UID = 501
	if _, err = store.Load(context.Background()); err == nil {
		t.Fatal("non-root journal adapter admitted")
	}
	if e.op.mutationCount() != 0 {
		t.Fatal("external monitor mutation")
	}
}

func TestResilienceStackModuleJournalRejectsDuplicateDependencyAndDisagreeingState(t *testing.T) {
	ctrl, repo, e, store := bridgeFixture(t)
	entry := store.Manifest.Services["core"]
	original := entry
	entry.DependsOn = []string{"redis", "redis", "llm"}
	store.Manifest.Services["core"] = entry
	if _, err := store.Load(context.Background()); err == nil {
		t.Fatal("duplicate logical dependency silently omitted the actual qdrant edge")
	}
	store.Manifest.Services["core"] = original
	e.fail = moduleupdate.Install
	if _, err := ctrl.Begin(context.Background(), moduleupdate.Request{OperationID: "op-disagree", ModuleID: "core", ReleaseID: "release-v2"}); !errors.Is(err, moduleupdate.ErrRecovery) {
		t.Fatalf("expected durable recovery state, got %v", err)
	}
	intent := *repo.state.PlannedUpdate
	intent.OperationID = "other-operation"
	repo.state.PlannedUpdate = &intent
	if _, err := store.Load(context.Background()); err == nil {
		t.Fatal("journal and monitor operation mismatch admitted")
	}
	if e.op.mutationCount() != 0 {
		t.Fatal("validation mutated fixture services")
	}
}
