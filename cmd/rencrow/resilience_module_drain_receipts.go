package main

// The deploy adapter cannot authorize a process stop merely from a readiness
// response, empty HTTP queue, /health, or an expired lease. This is the
// module-specific, authenticated owner-side receipt contract; it consumes the
// existing CORE ingress-fence and Gateway/Node drain owner evidence only when
// those implementations attest the complete coverage. No remote endpoint,
// credential, handler registration, or new live owner API is installed here.
import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

type resilienceModuleOwnerSeal struct {
	OperationID, ServiceID, ManifestSHA256, PlanSHA256        string
	OwnerEpoch, JournalEpoch, CheckpointSHA256                string
	Sealed, AllProcessWorkAttested, ExternalTerminalAttested  bool
	Accepted, Terminal, Checkpointed, Unknown, ExternalActive uint64
}
type resilienceModuleEffectReceipt struct {
	OperationID, ManifestSHA256, PlanSHA256, OwnerEpoch string
	Step                                                moduleupdate.Step
	Outcome                                             moduleupdate.Outcome
	TerminalAttested                                    bool
}
type resilienceModuleOwnerCommit struct {
	OperationID, ManifestSHA256, PlanSHA256, OwnerEpoch, CheckpointSHA256 string
	Step                                                                  moduleupdate.Step
	// Before the terminal monitor CAS: all sealed owner journals persisted
	// and verified; admission is still closed. Release only after CAS.
	SealsRetained, Ready, CheckpointVerified bool
}

// Trusted implementation is pinned to the canonical *owner* of the service,
// authenticated transport and durable owner receipt store. It must return
// errors if owner signatures, identity, exact request binding or the remote
// physical execution proof are unconfirmed. Ordinary agent bearer or a
// response-supplied boolean alone is not sufficient to implement this port.
type resilienceModuleReceiptAuthority interface {
	SealAndRead(context.Context, moduleupdate.Plan, moduleupdate.LaunchBinding) (resilienceModuleOwnerSeal, error)
	ReadEffect(context.Context, moduleupdate.Plan, moduleupdate.Step) (resilienceModuleEffectReceipt, error)
	VerifyCommit(context.Context, moduleupdate.Plan, moduleupdate.Step) (resilienceModuleOwnerCommit, error)
	ReleaseAfterTerminal(context.Context, moduleupdate.Record) error
}
type resilienceModuleReceiptPort struct {
	owner resilienceModuleReceiptAuthority
}

func ownerPlanDigest(p moduleupdate.Plan) string {
	b, e := json.Marshal(p)
	if e != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func matchesOwnerPlan(op, manifest, digest string, p moduleupdate.Plan) bool {
	return op == p.Request.OperationID && manifest == p.ManifestSHA256 && digest == ownerPlanDigest(p) && resilienceStackStateHashPattern.MatchString(digest)
}
func (r resilienceModuleReceiptPort) DrainExactTarget(ctx context.Context, p moduleupdate.Plan, b moduleupdate.LaunchBinding) error {
	if ctx.Err() != nil || r.owner == nil {
		return moduleupdate.ErrDenied
	}
	inScope := false
	for _, s := range p.Services {
		if s.ID == b.ServiceID && s.ModuleID == p.Request.ModuleID {
			inScope = true
		}
	}
	if !inScope {
		return moduleupdate.ErrDenied
	}
	a, e := r.owner.SealAndRead(ctx, p, b)
	if e != nil || !matchesOwnerPlan(a.OperationID, a.ManifestSHA256, a.PlanSHA256, p) || a.ServiceID != b.ServiceID || a.OwnerEpoch == "" || a.JournalEpoch == "" || !resilienceStackStateHashPattern.MatchString(a.CheckpointSHA256) || !a.Sealed || !a.AllProcessWorkAttested || !a.ExternalTerminalAttested || a.Unknown != 0 || a.ExternalActive != 0 || a.Terminal > a.Accepted || a.Checkpointed != a.Accepted-a.Terminal {
		return moduleupdate.ErrDeploymentUnproven
	}
	return nil
}
func (r resilienceModuleReceiptPort) ProveExactTerminal(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) (moduleupdate.Outcome, error) {
	if ctx.Err() != nil || r.owner == nil {
		return moduleupdate.Unknown, moduleupdate.ErrDenied
	}
	a, e := r.owner.ReadEffect(ctx, p, s)
	if e != nil || !a.TerminalAttested || a.OwnerEpoch == "" || !matchesOwnerPlan(a.OperationID, a.ManifestSHA256, a.PlanSHA256, p) || !reflect.DeepEqual(a.Step, s) || (a.Outcome != moduleupdate.Applied && a.Outcome != moduleupdate.NotApplied) {
		return moduleupdate.Unknown, moduleupdate.ErrDeploymentUnproven
	}
	return a.Outcome, nil
}
func (r resilienceModuleReceiptPort) VerifyFinalIngress(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) error {
	if ctx.Err() != nil || r.owner == nil || (s.Action != moduleupdate.CommitNew && s.Action != moduleupdate.CommitOld) {
		return moduleupdate.ErrDenied
	}
	a, e := r.owner.VerifyCommit(ctx, p, s)
	if e != nil || !matchesOwnerPlan(a.OperationID, a.ManifestSHA256, a.PlanSHA256, p) || !reflect.DeepEqual(a.Step, s) || a.OwnerEpoch == "" || !resilienceStackStateHashPattern.MatchString(a.CheckpointSHA256) || !a.SealsRetained || !a.Ready || !a.CheckpointVerified {
		return moduleupdate.ErrDeploymentUnproven
	}
	return nil
}
func (r resilienceModuleReceiptPort) ReleaseAfterCommit(ctx context.Context, rec moduleupdate.Record) error {
	if ctx.Err() != nil || r.owner == nil || (rec.Phase != moduleupdate.Committed && rec.Phase != moduleupdate.RolledBack) || rec.Pending != nil || rec.PlanSHA256 != ownerPlanDigest(rec.Plan) {
		return moduleupdate.ErrDenied
	}
	// Called only after the controller's protected terminal CAS succeeded (or
	// returned the exact existing receipt). Remote owner release must be
	// idempotent and bound to this receipt; an unknown outcome remains held.
	return r.owner.ReleaseAfterTerminal(ctx, rec)
}

var _ resilienceModuleDrainEvidence = resilienceModuleReceiptPort{}
