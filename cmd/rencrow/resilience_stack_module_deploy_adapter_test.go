package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

type fixtureModulePhysicalEvidence struct {
	exec  *bridgeExecutor
	flip  bool
	calls int
}

func (f *fixtureModulePhysicalEvidence) ObserveExecution(_ context.Context, b moduleupdate.LaunchBinding, snap resilienceStackSnapshot) (moduleupdate.Witness, error) {
	f.calls++
	w, ok := f.exec.witnesses[b.ServiceID]
	if !ok {
		return w, moduleupdate.ErrDenied
	}
	if f.flip && f.calls%2 == 0 {
		w.Epoch = "fixture-pid-reuse"
	}
	return w, nil
}

type fixtureModuleDrain struct {
	count   int
	unknown bool
}

func (f *fixtureModuleDrain) DrainExactTarget(context.Context, moduleupdate.Plan, moduleupdate.LaunchBinding) error {
	f.count++
	return nil
}
func (f *fixtureModuleDrain) ProveExactTerminal(context.Context, moduleupdate.Plan, moduleupdate.Step) (moduleupdate.Outcome, error) {
	if f.unknown {
		return moduleupdate.Unknown, nil
	}
	return moduleupdate.NotApplied, nil
}
func (f *fixtureModuleDrain) VerifyFinalIngress(context.Context, moduleupdate.Plan, moduleupdate.Step) error {
	return nil
}

func TestResilienceStackModuleLaunchAdapterExactMappingAndLoadedImageWitness(t *testing.T) {
	_, _, e, s := bridgeFixture(t)
	catalog := resilienceModuleCatalog{policy: &s}
	p := &fixtureModulePhysicalEvidence{exec: e}
	launcher := resilienceModuleLauncher{catalog: catalog, evidence: p}
	b, err := catalog.Service(context.Background(), s.Manifest.Services["core"])
	if err != nil {
		t.Fatal(err)
	}
	if w, err := launcher.Observe(context.Background(), b); err != nil || w != e.witnesses["core"] {
		t.Fatalf("exact launch evidence failed: %v %v", w, err)
	}
	wrong := b
	wrong.Label = "com.rencrow.portal"
	if err := launcher.Stop(context.Background(), wrong); err == nil || e.op.mutationCount() != 0 {
		t.Fatal("wrong bound target stopped")
	}
	p.flip = true
	if _, err := launcher.Observe(context.Background(), b); !errors.Is(err, moduleupdate.ErrDeploymentUnproven) {
		t.Fatal("PID reuse or image change not detected")
	}
	p.flip = false
	p.calls = 0
	if err := launcher.Stop(context.Background(), b); err != nil || e.op.mutationCount() != 1 {
		t.Fatalf("exact target fixture stop failed: %v", err)
	}
	if err := launcher.Start(context.Background(), b); err != nil || e.op.mutationCount() != 2 {
		t.Fatalf("exact target fixture start failed: %v", err)
	}
}

func TestResilienceStackModuleGuardSeparateRecoveryFromReplay(t *testing.T) {
	ctrl, repo, e, s := bridgeFixture(t)
	e.fail = moduleupdate.Install
	r, err := ctrl.Begin(context.Background(), moduleupdate.Request{OperationID: "op-guard", ModuleID: "core", ReleaseID: "release-v2"})
	if !errors.Is(err, moduleupdate.ErrRecovery) || r.Pending == nil {
		t.Fatal("need pending uncertainty")
	}
	g := resilienceModuleGuard{store: &s, drain: &fixtureModuleDrain{unknown: true}}
	if err = g.VerifyPending(context.Background(), r.Plan, *r.Pending); err == nil {
		t.Fatal("uncertain forward effect may be replayed")
	}
	if err = g.VerifyRecoveryPending(context.Background(), r.Plan, *r.Pending); err == nil {
		t.Fatal("unapproved recovery window admitted")
	}
	// Synthetic owner-authorized fresh recovery deadline. Production CAS
	// persists this via Controller.Recover before ResolvePending.
	repo.state.ModuleUpdateJournal.Active.RecoveryDeadline = time.Now().Add(time.Minute)
	if err = g.VerifyRecoveryPending(context.Background(), r.Plan, *r.Pending); err != nil {
		t.Fatalf("valid read-only recovery proof rejected: %v", err)
	}
	if o, err := g.ProveTerminal(context.Background(), r.Plan, *r.Pending); err != nil || o != moduleupdate.Unknown {
		t.Fatal("unknown physical outcome promoted")
	}
	if err = g.VerifyPending(context.Background(), r.Plan, *r.Pending); err == nil {
		t.Fatal("fresh recovery window enabled retrying unknown old mutation")
	}
	changed := *r.Pending
	changed.ServiceID = "llm"
	if err = g.VerifyRecoveryPending(context.Background(), r.Plan, changed); err == nil {
		t.Fatal("modified pending target admitted")
	}
}
