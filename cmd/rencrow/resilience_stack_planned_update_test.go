package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fakePlannedWitnessReader struct {
	op        *fakeResilienceStackOperator
	witnesses map[string]resiliencePlannedWitness
	errLabel  string
}

func (r *fakePlannedWitnessReader) ReadPlannedExecution(_ context.Context, svc resilienceStackService, artifact bool) (resiliencePlannedWitness, error) {
	if r.errLabel == svc.Label {
		return resiliencePlannedWitness{}, errors.New("fixture witness unknown")
	}
	w, ok := r.witnesses[svc.Label]
	if !ok {
		return resiliencePlannedWitness{}, errors.New("fixture witness absent")
	}
	if !artifact {
		return resiliencePlannedWitness{Process: w.Process}, nil
	}
	return w, nil
}
func makePlannedFixture(t *testing.T, labels ...string) (resilienceStackPlan, *fakeResilienceStackOperator, *fakePlannedWitnessReader, resilienceStackState, resiliencePlannedUpdate, *fakeResilienceStackStateStore, time.Time) {
	t.Helper()
	p := resilienceStackFixture(t)
	for _, label := range labels {
		if label == "com.rencrow.board-gateway.lan" {
			p.Services = append(p.Services, resilienceStackService{Label: label, Domain: resilienceStackDomain, PlistPath: "/Library/LaunchDaemons/" + label + ".plist", Dependencies: []string{"com.rencrow.board-gateway.public"}, Readiness: resilienceStackReadiness{Kind: "tcp", Address: "127.0.0.1:19001", TimeoutSeconds: 5}})
		}
	}
	o := newFakeResilienceStackOperator(p, 42)
	r := &fakePlannedWitnessReader{op: o, witnesses: map[string]resiliencePlannedWitness{}}
	state := resilienceStackState{CorePID: 42}
	store := &fakeResilienceStackStateStore{state: state}
	hash, e := resilienceStackPlanSHA256(p)
	if e != nil {
		t.Fatal(e)
	}
	now := time.Now()
	u := resiliencePlannedUpdate{Schema: resiliencePlannedSchema, OperationID: "op-1", ModuleID: "fixture-module", ReleaseID: "release-2", PlanSHA256: hash, PolicySHA256: strings.Repeat("c", 64), Phase: plannedPrepared, StartedUnix: now.Add(-time.Minute).Unix(), DeadlineUnix: now.Add(5 * time.Minute).Unix(), Baseline: map[string]resiliencePlannedProcess{}}
	wanted := map[string]bool{}
	for _, l := range labels {
		wanted[l] = true
	}
	for _, s := range p.Services {
		x := o.states[s.Label]
		proc := resiliencePlannedProcess{PID: x.PID, Loaded: x.Loaded, Running: x.Running, Disabled: x.Disabled, ProcessIdentity: "old-start:" + s.Label}
		w := resiliencePlannedWitness{Process: proc, Version: "v1", ArtifactSHA256: strings.Repeat("a", 64), ExecutionIdentity: "old-exec:" + s.Label}
		r.witnesses[s.Label] = w
		u.Baseline[s.Label] = proc
		if wanted[s.Label] {
			u.Targets = append(u.Targets, resiliencePlannedTarget{Label: s.Label, Domain: s.Domain, PreviousVersion: w.Version, PreviousArtifactSHA256: w.ArtifactSHA256, PreviousExecutionIdentity: w.ExecutionIdentity, ExpectedVersion: "v2", ExpectedArtifactSHA256: strings.Repeat("b", 64), ExpectedExecutionIdentity: "new-exec:" + s.Label})
		}
	}
	for _, label := range labels {
		if label == "com.rencrow.core" {
			u.ToleratedDependents = []string{"com.rencrow.board-gateway.public", "com.rencrow.portal"}
		}
	}
	if len(u.Targets) != len(labels) {
		t.Fatal("fixture target missing")
	}
	return p, o, r, state, u, store, now
}
func beginFixture(t *testing.T, p resilienceStackPlan, o *fakeResilienceStackOperator, r *fakePlannedWitnessReader, state resilienceStackState, u resiliencePlannedUpdate, store *fakeResilienceStackStateStore, now time.Time) resilienceStackState {
	t.Helper()
	s, e := beginResiliencePlannedUpdate(context.Background(), p, 0, state, u, o, r, store, now)
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func advanceFixture(t *testing.T, s resilienceStackState, phase string, store *fakeResilienceStackStateStore, now time.Time) resilienceStackState {
	t.Helper()
	x, e := advanceResiliencePlannedUpdate(s, 0, s.PlannedUpdate.OperationID, phase, store, now)
	if e != nil {
		t.Fatal(e)
	}
	return x
}
func switchFixture(o *fakeResilienceStackOperator, r *fakePlannedWitnessReader, target resiliencePlannedTarget, newPID int, rollback bool) {
	x := o.states[target.Label]
	x.PID = newPID
	x.Running = true
	x.Loaded = true
	x.Disabled = false
	o.states[target.Label] = x
	w := r.witnesses[target.Label]
	w.Process = resiliencePlannedProcess{PID: newPID, Loaded: true, Running: true, ProcessIdentity: fmt.Sprintf("start-%d", newPID)}
	if rollback {
		w.Version = target.PreviousVersion
		w.ArtifactSHA256 = target.PreviousArtifactSHA256
		w.ExecutionIdentity = target.PreviousExecutionIdentity
	} else {
		w.Version = target.ExpectedVersion
		w.ArtifactSHA256 = target.ExpectedArtifactSHA256
		w.ExecutionIdentity = target.ExpectedExecutionIdentity
	}
	r.witnesses[target.Label] = w
}
func TestResilienceStackPlannedCoreKeepAliveIsNotIncident(t *testing.T) {
	p, o, r, s, u, store, now := makePlannedFixture(t, "com.rencrow.core")
	s = beginFixture(t, p, o, r, s, u, store, now)
	s = advanceFixture(t, s, plannedApplying, store, now)
	// Expected brief target outage and same-PID dependent readiness failure.
	o.states["com.rencrow.core"] = resilienceStackSnapshot{}
	o.failReadiness = "com.rencrow.portal"
	z, e := reconcileResilienceStack(context.Background(), p, 0, false, s, o, store)
	if e != nil || z.Action != "planned-update" || o.mutationCount() != 0 || !reflect.DeepEqual(z.Updating, []string{"com.rencrow.core"}) || !reflect.DeepEqual(z.DependentDegraded, []string{"com.rencrow.portal"}) || store.state.CorePID != 42 {
		t.Fatalf("planned stop caused incident recovery: %+v %v", z, e)
	}
	// KeepAlive restarts healthy new CORE at a new PID; monitor cannot adopt
	// it until independently verified artifact/version/process witness.
	switchFixture(o, r, u.Targets[0], 84, false)
	o.failReadiness = ""
	z, e = reconcileResilienceStack(context.Background(), p, 0, false, store.state, o, store)
	if e != nil || z.Action != "planned-update" || store.state.CorePID != 42 || o.mutationCount() != 0 {
		t.Fatalf("monitor adopted naked PID: %+v %v", z, e)
	}
	s = advanceFixture(t, store.state, plannedVerifying, store, now)
	s, e = finishResiliencePlannedUpdate(context.Background(), p, 0, s, u.OperationID, plannedCommit, o, r, store, now)
	if e != nil || s.PlannedUpdate != nil || s.CorePID != 84 || s.LastPlannedUpdate == nil || s.LastPlannedUpdate.Outcome != plannedCommit {
		t.Fatalf("target only baseline adoption failed: %+v %v", s, e)
	}
	z, e = reconcileResilienceStack(context.Background(), p, 0, false, s, o, store)
	if e != nil || z.Action != "noop" || z.Reason != "healthy" || o.mutationCount() != 0 {
		t.Fatalf("planned CORE restart triggered whole stack: %+v %v", z, e)
	}
}
func TestResilienceStackPlannedNonCoreUpdateStillDetectsRealCoreIncident(t *testing.T) {
	p, o, r, s, u, store, now := makePlannedFixture(t, "com.rencrow.portal")
	s = beginFixture(t, p, o, r, s, u, store, now)
	s = advanceFixture(t, s, plannedApplying, store, now)
	switchFixture(o, r, u.Targets[0], 204, false)
	// Genuine non-target CORE process change, not a planned transition.
	oldCore := o.states["com.rencrow.core"]
	oldCore.PID = 123
	o.states["com.rencrow.core"] = oldCore
	coreW := r.witnesses["com.rencrow.core"]
	coreW.Process.PID = 123
	coreW.Process.ProcessIdentity = "unexpected-core-start"
	r.witnesses["com.rencrow.core"] = coreW
	z, e := reconcileResilienceStack(context.Background(), p, 0, false, s, o, store)
	if e != nil || z.Action != "planned-update-recovery-required" || !reflect.DeepEqual(z.UpdateIncidents, []string{"com.rencrow.core"}) || !store.state.PlannedUpdate.AbortRequired || o.mutationCount() != 0 {
		t.Fatalf("unrelated fault masked or competing restart: %+v %v", z, e)
	}
	// Only owner target rollback releases the protected update. The old
	// non-target CORE baseline deliberately survives, so genuine recovery runs.
	s = advanceFixture(t, store.state, plannedRollingBack, store, now)
	switchFixture(o, r, u.Targets[0], 205, true)
	s, e = finishResiliencePlannedUpdate(context.Background(), p, 0, s, u.OperationID, plannedRollback, o, r, store, now)
	if e != nil || s.CorePID != 42 || s.PlannedUpdate != nil || s.LastPlannedUpdate.Outcome != plannedRollback || !reflect.DeepEqual(s.LastPlannedUpdate.Incidents, []string{"com.rencrow.core"}) {
		t.Fatalf("target rollback lost unrelated incident: %+v %v", s, e)
	}
	z, e = reconcileResilienceStack(context.Background(), p, 0, false, s, o, store)
	if e != nil || z.Action != "restarted" || o.mutationCount() == 0 {
		t.Fatalf("genuine incident no longer recovered normally: %+v %v", z, e)
	}
}
func TestResilienceStackPlannedMultiTargetAndUnrelatedReadiness(t *testing.T) {
	p, o, r, s, u, store, now := makePlannedFixture(t, "com.rencrow.board-gateway.public", "com.rencrow.board-gateway.lan")
	s = beginFixture(t, p, o, r, s, u, store, now)
	s = advanceFixture(t, s, plannedApplying, store, now)
	for _, v := range u.Targets {
		o.states[v.Label] = resilienceStackSnapshot{}
	}
	z, e := reconcileResilienceStack(context.Background(), p, 0, false, s, o, store)
	if e != nil || z.Action != "planned-update" || len(z.Updating) != 2 || o.mutationCount() != 0 {
		t.Fatalf("module fanout escaped scope: %+v %v", z, e)
	}
	o.failReadiness = "com.rencrow.redis"
	z, e = reconcileResilienceStack(context.Background(), p, 0, false, store.state, o, store)
	if e != nil || z.Action != "planned-update-recovery-required" || !reflect.DeepEqual(z.UpdateIncidents, []string{"com.rencrow.redis"}) || o.mutationCount() != 0 {
		t.Fatalf("unrelated outage suppressed: %+v %v", z, e)
	}
}
func TestResilienceStackPlannedInvalidIntentAndAuthority(t *testing.T) {
	p, o, r, s, u, store, now := makePlannedFixture(t, "com.rencrow.core")
	if _, e := beginResiliencePlannedUpdate(context.Background(), p, 501, s, u, o, r, store, now); e == nil || store.writes != 0 || len(o.events) != 0 {
		t.Fatal("non-root admission reached monitor")
	}
	wrong := u
	wrong.PlanSHA256 = strings.Repeat("d", 64)
	s.PlannedUpdate = &wrong
	if _, e := reconcileResilienceStack(context.Background(), p, 0, false, s, o, store); e == nil || len(o.events) != 0 {
		t.Fatal("different plan reached inspection")
	}
	s.PlannedUpdate = nil
	s = beginFixture(t, p, o, r, s, u, store, now)
	before := len(o.events)
	if _, e := beginResiliencePlannedUpdate(context.Background(), p, 0, s, u, o, r, store, now); e == nil || len(o.events) != before {
		t.Fatal("second/parallel owner bypassed active intent")
	}
	if _, e := reconcileResilienceStack(context.Background(), p, 0, true, s, o, store); e == nil || store.state.CorePID != 42 {
		t.Fatal("global hold erased planned baseline")
	}
	s.PendingPlanSHA256 = strings.Repeat("a", 64)
	if _, e := reconcileResilienceStack(context.Background(), p, 0, false, s, o, store); e == nil {
		t.Fatal("overlapping incident and update accepted")
	}
}
func TestResilienceStackPlannedExpiryAndPreparedUnexpectedPID(t *testing.T) {
	p, o, r, s, u, store, now := makePlannedFixture(t, "com.rencrow.core")
	s = beginFixture(t, p, o, r, s, u, store, now)
	switchFixture(o, r, u.Targets[0], 84, false)
	z, e := reconcileResilienceStack(context.Background(), p, 0, false, s, o, store)
	if e != nil || z.Action != "planned-update-recovery-required" || !store.state.PlannedUpdate.AbortRequired || o.mutationCount() != 0 {
		t.Fatal("unapproved pre-mutation PID transition treated as normal")
	}
	p, o, r, s, u, store, now = makePlannedFixture(t, "com.rencrow.core")
	s = beginFixture(t, p, o, r, s, u, store, now)
	s = advanceFixture(t, s, plannedApplying, store, now)
	u2 := *s.PlannedUpdate
	u2.StartedUnix = now.Add(-10 * time.Minute).Unix()
	u2.DeadlineUnix = now.Add(-time.Minute).Unix()
	s.PlannedUpdate = &u2
	z, e = reconcileResilienceStack(context.Background(), p, 0, false, s, o, store)
	if e != nil || z.Action != "planned-update-recovery-required" || !store.state.PlannedUpdate.AbortRequired || o.mutationCount() != 0 {
		t.Fatal("expired abandoned plan cleared or hid recovery")
	}
	if _, e = advanceResiliencePlannedUpdate(store.state, 0, u.OperationID, plannedVerifying, store, now); e == nil {
		t.Fatal("expired plan advanced to commit")
	}
	if _, e = advanceResiliencePlannedUpdate(store.state, 0, u.OperationID, plannedRollingBack, store, now); e != nil {
		t.Fatal("expired target rollback blocked")
	}
}
func TestResilienceStackPlannedWitnessAndSaveFailures(t *testing.T) {
	p, o, r, s, u, store, now := makePlannedFixture(t, "com.rencrow.core")
	store.failNextSave = true
	if _, e := beginResiliencePlannedUpdate(context.Background(), p, 0, s, u, o, r, store, now); e == nil || store.state.PlannedUpdate != nil || o.mutationCount() != 0 {
		t.Fatal("durable admission save failure lost")
	}
	s = beginFixture(t, p, o, r, s, u, store, now)
	s = advanceFixture(t, s, plannedApplying, store, now)
	switchFixture(o, r, u.Targets[0], 84, false)
	s = advanceFixture(t, s, plannedVerifying, store, now)
	w := r.witnesses["com.rencrow.core"]
	bad := w
	bad.Version = "wrong"
	r.witnesses["com.rencrow.core"] = bad
	if _, e := finishResiliencePlannedUpdate(context.Background(), p, 0, s, u.OperationID, plannedCommit, o, r, store, now); e == nil || store.state.CorePID != 42 {
		t.Fatal("wrong live artifact/version accepted")
	}
	r.witnesses["com.rencrow.core"] = w
	non := r.witnesses["com.rencrow.redis"]
	prev := non
	non.Process.ProcessIdentity = "reused-pid"
	r.witnesses["com.rencrow.redis"] = non
	if _, e := finishResiliencePlannedUpdate(context.Background(), p, 0, s, u.OperationID, plannedCommit, o, r, store, now); e == nil {
		t.Fatal("non-target same numerical PID but new process identity accepted")
	}
	r.witnesses["com.rencrow.redis"] = prev
	store.failNextSave = true
	if _, e := finishResiliencePlannedUpdate(context.Background(), p, 0, s, u.OperationID, plannedCommit, o, r, store, now); e == nil || store.state.CorePID != 42 || store.state.PlannedUpdate == nil {
		t.Fatal("failed atomic commit discarded recovery intent")
	}
}
func TestResilienceStackPlannedIntentionallyStoppedNonTargetPreserved(t *testing.T) {
	p, o, r, s, u, store, now := makePlannedFixture(t, "com.rencrow.core")
	o.states["com.rencrow.redis"] = resilienceStackSnapshot{Disabled: true}
	u.Baseline["com.rencrow.redis"] = resiliencePlannedProcess{Disabled: true}
	s = beginFixture(t, p, o, r, s, u, store, now)
	s = advanceFixture(t, s, plannedApplying, store, now)
	switchFixture(o, r, u.Targets[0], 84, false)
	z, e := reconcileResilienceStack(context.Background(), p, 0, false, s, o, store)
	if e != nil || z.Action != "planned-update" || store.state.CorePID != 42 || o.mutationCount() != 0 {
		t.Fatal("intentional non-target stop changed")
	}
	s = advanceFixture(t, store.state, plannedVerifying, store, now)
	s, e = finishResiliencePlannedUpdate(context.Background(), p, 0, s, u.OperationID, plannedCommit, o, r, store, now)
	if e != nil || s.CorePID != 84 || !o.states["com.rencrow.redis"].Disabled || o.mutationCount() != 0 {
		t.Fatal("intentional non-target start")
	}
	// A disabled service cannot become an update target by submitting it.
	p, o, r, s, u, store, now = makePlannedFixture(t, "com.rencrow.redis")
	o.states["com.rencrow.redis"] = resilienceStackSnapshot{Disabled: true}
	u.Baseline["com.rencrow.redis"] = resiliencePlannedProcess{Disabled: true}
	if _, e := beginResiliencePlannedUpdate(context.Background(), p, 0, s, u, o, r, store, now); e == nil {
		t.Fatal("disabled target admitted")
	}
}
func TestResilienceStackPlannedStatePersistenceAndLegacyCompatibility(t *testing.T) {
	p, o, r, s, u, store, now := makePlannedFixture(t, "com.rencrow.core")
	s = beginFixture(t, p, o, r, s, u, store, now)
	b, e := json.Marshal(s)
	if e != nil {
		t.Fatal(e)
	}
	var got resilienceStackState
	if e = json.Unmarshal(b, &got); e != nil || !reflect.DeepEqual(s, got) {
		t.Fatalf("planned state durable roundtrip %+v %v", got, e)
	}
	var legacy resilienceStackState
	if e = json.Unmarshal([]byte(`{"core_pid":42}`), &legacy); e != nil || validateResilienceStackStateFields(legacy) != nil || legacy.PlannedUpdate != nil {
		t.Fatal("old state rejected")
	}
}
