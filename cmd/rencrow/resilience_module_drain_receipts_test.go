package main

import (
	"context"
	"errors"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"strings"
	"testing"
)

type fixtureModuleReceiptAuthority struct {
	seal        resilienceModuleOwnerSeal
	effect      resilienceModuleEffectReceipt
	commit      resilienceModuleOwnerCommit
	released    int
	failRelease bool
}

func (f *fixtureModuleReceiptAuthority) SealAndRead(context.Context, moduleupdate.Plan, moduleupdate.LaunchBinding) (resilienceModuleOwnerSeal, error) {
	return f.seal, nil
}
func (f *fixtureModuleReceiptAuthority) ReadEffect(context.Context, moduleupdate.Plan, moduleupdate.Step) (resilienceModuleEffectReceipt, error) {
	return f.effect, nil
}
func (f *fixtureModuleReceiptAuthority) VerifyCommit(context.Context, moduleupdate.Plan, moduleupdate.Step) (resilienceModuleOwnerCommit, error) {
	return f.commit, nil
}
func (f *fixtureModuleReceiptAuthority) ReleaseAfterTerminal(context.Context, moduleupdate.Record) error {
	f.released++
	if f.failRelease {
		return errors.New("fixture release unavailable")
	}
	return nil
}
func fixtureReceipt(t *testing.T) (moduleupdate.Plan, moduleupdate.Step, moduleupdate.LaunchBinding, *fixtureModuleReceiptAuthority) {
	t.Helper()
	p := moduleupdate.Plan{Request: moduleupdate.Request{OperationID: "op-1", ModuleID: "core", ReleaseID: "release-v2"}, ManifestSHA256: strings.Repeat("a", 64), Services: []moduleupdate.Service{{ID: "core", ModuleID: "core"}}}
	d := ownerPlanDigest(p)
	s := moduleupdate.Step{Action: moduleupdate.Stop, ServiceID: "core"}
	b := moduleupdate.LaunchBinding{ServiceID: "core"}
	f := &fixtureModuleReceiptAuthority{seal: resilienceModuleOwnerSeal{OperationID: p.Request.OperationID, ServiceID: "core", ManifestSHA256: p.ManifestSHA256, PlanSHA256: d, OwnerEpoch: "owner-epoch", JournalEpoch: "journal-epoch", CheckpointSHA256: strings.Repeat("b", 64), Sealed: true, AllProcessWorkAttested: true, ExternalTerminalAttested: true, Accepted: 3, Terminal: 2, Checkpointed: 1}, effect: resilienceModuleEffectReceipt{OperationID: p.Request.OperationID, ManifestSHA256: p.ManifestSHA256, PlanSHA256: d, OwnerEpoch: "owner-epoch", Step: s, Outcome: moduleupdate.NotApplied, TerminalAttested: true}, commit: resilienceModuleOwnerCommit{OperationID: p.Request.OperationID, ManifestSHA256: p.ManifestSHA256, PlanSHA256: d, OwnerEpoch: "owner-epoch", CheckpointSHA256: strings.Repeat("b", 64), Step: moduleupdate.Step{Action: moduleupdate.CommitNew}, SealsRetained: true, Ready: true, CheckpointVerified: true}}
	return p, s, b, f
}
func TestResilienceStackModuleOwnerDrainMustProveAllAcceptedWorkAndUpstream(t *testing.T) {
	p, s, b, f := fixtureReceipt(t)
	r := resilienceModuleReceiptPort{owner: f}
	if e := r.DrainExactTarget(context.Background(), p, b); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"http-only", "checkpoint-missing", "external-active", "external-not-proven", "unknown", "wrong-target", "wrong-operation"} {
		t.Run(name, func(t *testing.T) {
			copy := *f
			switch name {
			case "http-only":
				copy.seal.AllProcessWorkAttested = false
			case "checkpoint-missing":
				copy.seal.Checkpointed = 0
			case "external-active":
				copy.seal.ExternalActive = 1
			case "external-not-proven":
				copy.seal.ExternalTerminalAttested = false
			case "unknown":
				copy.seal.Unknown = 1
			case "wrong-target":
				copy.seal.ServiceID = "other"
			case "wrong-operation":
				copy.seal.OperationID = "op-other"
			}
			rr := resilienceModuleReceiptPort{owner: &copy}
			if e := rr.DrainExactTarget(context.Background(), p, b); e == nil {
				t.Fatal("unproven drain admitted")
			}
		})
	}
	if o, e := r.ProveExactTerminal(context.Background(), p, s); e != nil || o != moduleupdate.NotApplied {
		t.Fatal("verified terminal outcome failed")
	}
	f.effect.TerminalAttested = false
	if o, e := r.ProveExactTerminal(context.Background(), p, s); e == nil || o != moduleupdate.Unknown {
		t.Fatal("unknown effect promoted")
	}
	if e := r.VerifyFinalIngress(context.Background(), p, f.commit.Step); e != nil || f.released != 0 {
		t.Fatal("seal released before atomic terminal state")
	}
	if e := r.ReleaseAfterCommit(context.Background(), moduleupdate.Record{Plan: p, Phase: moduleupdate.Applying, PlanSHA256: ownerPlanDigest(p)}); e == nil || f.released != 0 {
		t.Fatal("nonterminal state release admitted")
	}
	f.failRelease = true
	if e := r.ReleaseAfterCommit(context.Background(), moduleupdate.Record{Plan: p, Phase: moduleupdate.Committed, PlanSHA256: ownerPlanDigest(p)}); e == nil {
		t.Fatal("failed release reported success")
	}
}
