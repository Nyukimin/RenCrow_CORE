package main

// A bridge, not a privileged service. One root-protected atomic state write
// contains both the generic moduleupdate journal and the exact launchd
// monitor intent/baseline. A future independently authenticated owner broker
// must hold acquireResilienceStackLock() across the transaction and supply
// the protected manifest/binding and live witness adapter. No caller path,
// shell command, sudo grant, or production entry point is added here.
import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

type resilienceModuleBinding struct {
	Label  string `json:"label"`
	Domain string `json:"domain"`
}

type resilienceModuleStateRepository interface {
	Load() (resilienceStackState, error)
	Save(resilienceStackState) error
}

func (resilienceStackFileStateStore) Load() (resilienceStackState, error) {
	return readResilienceStackState()
}

// Logical service ID -> exact protected launchd target, not string
// substitution. Both the canonical launch plan and the trusted release
// manifest / bindings must match the durable record.
type resilienceModuleJournalStore struct {
	UID        int
	Plan       resilienceStackPlan
	Manifest   moduleupdate.Manifest
	Bindings   map[string]resilienceModuleBinding
	Repository resilienceModuleStateRepository
	Operator   resilienceStackOperator
	Witness    resiliencePlannedWitnessReader
	Now        func() time.Time
}

type resilienceJournalSaveFunc func(resilienceStackState) error

func (f resilienceJournalSaveFunc) Save(s resilienceStackState) error { return f(s) }

func jsonSHA256(v any) (string, error) {
	b, e := json.Marshal(v)
	if e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", sha256.Sum256(b)), nil
}

func cloneModuleJournal(j moduleupdate.Journal) (moduleupdate.Journal, error) {
	var out moduleupdate.Journal
	b, e := json.Marshal(j)
	if e != nil {
		return out, e
	}
	e = json.Unmarshal(b, &out)
	return out, e
}

func validateResilienceModuleJournalState(state resilienceStackState) error {
	j := state.ModuleUpdateJournal
	if j == nil {
		return nil
	}
	if j.Revision == 0 {
		return errors.New("protected module journal revision invalid")
	}
	if j.Active != nil {
		u := state.PlannedUpdate
		if u == nil || u.OperationID != j.Active.Plan.Request.OperationID || u.ModuleID != j.Active.Plan.Request.ModuleID || u.ReleaseID != j.Active.Plan.Request.ReleaseID {
			return errors.New("module update journal and monitor intent disagree")
		}
	} else if state.PlannedUpdate != nil {
		return errors.New("module journal completed while monitor still owns update")
	}
	return nil
}

func (a resilienceModuleJournalStore) boundPolicy() (map[string]resilienceStackService, string, string, error) {
	if a.UID != 0 || a.Repository == nil || a.Operator == nil || a.Witness == nil || a.Now == nil {
		return nil, "", "", moduleupdate.ErrDenied
	}
	if err := validateResilienceStackPlanForOperator(a.Plan, a.Operator); err != nil {
		return nil, "", "", err
	}
	if len(a.Bindings) != len(a.Plan.Services) || len(a.Bindings) != len(a.Manifest.Services) {
		return nil, "", "", errors.New("protected service binding does not cover exact plan")
	}
	byLabel := map[string]resilienceStackService{}
	for _, s := range a.Plan.Services {
		byLabel[s.Label] = s
	}
	result := map[string]resilienceStackService{}
	seen := map[string]bool{}
	for id, bind := range a.Bindings {
		s, ok := byLabel[bind.Label]
		entry, exists := a.Manifest.Services[id]
		if !ok || !exists || seen[bind.Label] || bind.Domain != s.Domain || entry.ID != id {
			return nil, "", "", errors.New("logical service binding is not exact canonical launchd target")
		}
		seen[bind.Label] = true
		result[id] = s
	}
	// Same dependency graph is mandatory; do not omit an actual dependency or
	// infer a launchd label by rewriting the logical service name.
	for id, entry := range a.Manifest.Services {
		exact := map[string]bool{}
		for _, d := range result[id].Dependencies {
			exact[d] = true
		}
		if len(exact) != len(entry.DependsOn) {
			return nil, "", "", errors.New("protected manifest differs from launchd dependency graph")
		}
		for _, d := range entry.DependsOn {
			actual, ok := result[d]
			if !ok || !exact[actual.Label] {
				return nil, "", "", errors.New("dependency binding differs from launchd graph")
			}
			delete(exact, actual.Label) // reject duplicate or omitted actual edges
		}
	}
	manifestHash, e := jsonSHA256(a.Manifest)
	if e != nil {
		return nil, "", "", e
	}
	// Include binding in root-owned policy hash; same manifest with a
	// differently mapped launchd target is a different protected release policy.
	policyHash, e := jsonSHA256(struct {
		Manifest moduleupdate.Manifest
		Bindings map[string]resilienceModuleBinding
	}{a.Manifest, a.Bindings})
	return result, manifestHash, policyHash, e
}

func (a resilienceModuleJournalStore) Load(ctx context.Context) (moduleupdate.Journal, error) {
	var zero moduleupdate.Journal
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if _, _, _, err := a.boundPolicy(); err != nil {
		return zero, err
	}
	state, err := a.Repository.Load()
	if err != nil {
		return zero, err
	}
	if err := validateResilienceStackStateFields(state); err != nil {
		return zero, err
	}
	if state.ModuleUpdateJournal == nil {
		if state.PlannedUpdate != nil || state.PendingPlanSHA256 != "" {
			return zero, moduleupdate.ErrBusy
		}
		return zero, nil
	}
	j, err := cloneModuleJournal(*state.ModuleUpdateJournal)
	if err != nil {
		return zero, err
	}
	if state.PlannedUpdate != nil && state.PlannedUpdate.AbortRequired && j.Active != nil && j.Active.Phase != moduleupdate.RollingBack {
		// Monitor detected an unrelated real incident or an expired update.
		// Retain all exact Pending/Undo/MutationStarted evidence; recovery may
		// resolve the target, never resume forward mutations blindly.
		j.Active.Phase = moduleupdate.RecoveryRequired
	}
	return j, nil
}

func (a resilienceModuleJournalStore) intent(ctx context.Context, record moduleupdate.Record) (resiliencePlannedUpdate, error) {
	var u resiliencePlannedUpdate
	byID, manifestHash, policyHash, e := a.boundPolicy()
	if e != nil {
		return u, e
	}
	p := record.Plan
	sha, e := jsonSHA256(p)
	if e != nil || sha != record.PlanSHA256 || p.ManifestSHA256 != manifestHash || len(p.Baseline) != len(byID) {
		return u, errors.New("module update record differs from protected manifest/plan")
	}
	// Cross-check release selection against the actual protected policy.
	module, ok := a.Manifest.Modules[p.Request.ModuleID]
	if !ok {
		return u, moduleupdate.ErrDenied
	}
	release, ok := module.Releases[p.Request.ReleaseID]
	if !ok || !reflect.DeepEqual(release.Artifacts, p.Artifacts) || len(p.Services) != len(module.Services) {
		return u, moduleupdate.ErrDenied
	}
	planHash, e := resilienceStackPlanSHA256(a.Plan)
	if e != nil {
		return u, e
	}
	u = resiliencePlannedUpdate{Schema: resiliencePlannedSchema, OperationID: p.Request.OperationID, ModuleID: p.Request.ModuleID, ReleaseID: p.Request.ReleaseID, PlanSHA256: planHash, PolicySHA256: policyHash, Phase: plannedPrepared, StartedUnix: p.StartedAt.Unix(), DeadlineUnix: p.Deadline.Unix(), Baseline: map[string]resiliencePlannedProcess{}}
	for logical, old := range p.Baseline {
		s, ok := byID[logical]
		if !ok || !old.Known {
			return u, errors.New("module update baseline missing canonical service")
		}
		snap, e := a.Operator.Inspect(ctx, s)
		if e != nil {
			return u, e
		}
		if snap.PID != old.PID || snap.Running != old.Running {
			return u, errors.New("launchd and protected witness baseline differ")
		}
		entry := a.Manifest.Services[logical]
		base := resiliencePlannedProcess{PID: old.PID, ProcessIdentity: old.Epoch, Loaded: snap.Loaded, Running: snap.Running, Disabled: snap.Disabled, IntentionallyStopped: entry.IntentionallyStopped}
		u.Baseline[s.Label] = base
	}
	for _, logical := range p.Services {
		s, ok := byID[logical.ID]
		if !ok {
			return u, moduleupdate.ErrDenied
		}
		old, newArtifact := p.Baseline[logical.ID], p.Artifacts[logical.ID]
		u.Targets = append(u.Targets, resiliencePlannedTarget{Label: s.Label, Domain: s.Domain, PreviousVersion: old.Identity.Version, PreviousArtifactSHA256: old.Identity.Digest, PreviousExecutionIdentity: old.Identity.ExecutableID, ExpectedVersion: newArtifact.Identity.Version, ExpectedArtifactSHA256: newArtifact.Identity.Digest, ExpectedExecutionIdentity: newArtifact.Identity.ExecutableID})
	}
	for _, id := range p.TransientDependents {
		svc, ok := byID[id]
		if !ok {
			return u, moduleupdate.ErrDenied
		}
		u.ToleratedDependents = append(u.ToleratedDependents, svc.Label)
	}
	return u, validatePlannedUpdateForPlan(&u, a.Plan, planHash)
}

func sameModuleRecordPlan(a, b moduleupdate.Record) bool {
	return a.PlanSHA256 == b.PlanSHA256 && reflect.DeepEqual(a.Plan, b.Plan)
}
func oldReceiptsPreserved(old, next map[string]moduleupdate.Record) bool {
	for key, record := range old {
		if other, ok := next[key]; !ok || !reflect.DeepEqual(record, other) {
			return false
		}
	}
	return true
}

// CompareSwap is called ONLY by the trusted controller under Authority's
// shared root monitor lock. Its Save atomically replaces the root state
// file; it never starts/stops a process or grants permission.
func (a resilienceModuleJournalStore) CompareSwap(ctx context.Context, expected uint64, next moduleupdate.Journal) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	_, manifestHash, policyHash, err := a.boundPolicy()
	if err != nil {
		return err
	}
	state, err := a.Repository.Load()
	if err != nil {
		return err
	}
	if err := validateResilienceStackStateFields(state); err != nil {
		return err
	}
	old := moduleupdate.Journal{}
	if state.ModuleUpdateJournal != nil {
		old = *state.ModuleUpdateJournal
	}
	if old.Revision != expected || expected == ^uint64(0) || next.Revision != expected+1 || !oldReceiptsPreserved(old.Completed, next.Completed) {
		return moduleupdate.ErrConflict
	}
	copyNext, err := cloneModuleJournal(next)
	if err != nil {
		return err
	}
	save := resilienceJournalSaveFunc(func(s resilienceStackState) error {
		s.ModuleUpdateJournal = &copyNext
		if err := validateResilienceStackStateFields(s); err != nil {
			return err
		}
		return a.Repository.Save(s)
	})
	if old.Active == nil {
		if next.Active == nil || next.Active.Phase != moduleupdate.Prepared || next.Active.Pending != nil || next.Active.MutationStarted || len(old.Completed) != len(next.Completed) || state.PlannedUpdate != nil || state.PendingPlanSHA256 != "" {
			return moduleupdate.ErrConflict
		}
		if _, oldReceipt := old.Completed[next.Active.Plan.Request.OperationID]; oldReceipt {
			return moduleupdate.ErrConflict
		}
		u, e := a.intent(ctx, *next.Active)
		if e != nil {
			return e
		}
		_, e = beginResiliencePlannedUpdate(ctx, a.Plan, a.UID, state, u, a.Operator, a.Witness, save, a.Now())
		return e
	}
	u := state.PlannedUpdate
	recordHash, hashErr := jsonSHA256(old.Active.Plan)
	if hashErr != nil || recordHash != old.Active.PlanSHA256 || old.Active.Plan.ManifestSHA256 != manifestHash || u == nil || u.PolicySHA256 != policyHash {
		return moduleupdate.ErrConflict
	}
	if next.Active != nil {
		if len(old.Completed) != len(next.Completed) || !sameModuleRecordPlan(*old.Active, *next.Active) {
			return moduleupdate.ErrConflict
		}
		updated := *u
		switch next.Active.Phase {
		case moduleupdate.Prepared:
			if u.Phase != plannedPrepared {
				return moduleupdate.ErrConflict
			}
		case moduleupdate.Applying:
			if u.AbortRequired || u.Phase == plannedRollingBack || u.Phase == plannedRecoveryRequired {
				return moduleupdate.ErrRecovery
			}
			updated.Phase = plannedApplying
		case moduleupdate.RollingBack:
			updated.Phase = plannedRollingBack
		case moduleupdate.RecoveryRequired:
			updated.Phase = plannedRecoveryRequired
			updated.AbortRequired = true
		default:
			return moduleupdate.ErrConflict
		}
		nextState := state
		nextState.PlannedUpdate = &updated
		return save.Save(nextState)
	}
	// Terminal controller receipt must belong to the exact active operation.
	id := u.OperationID
	receipt, ok := next.Completed[id]
	if !ok || len(next.Completed) != len(old.Completed)+1 || !sameModuleRecordPlan(*old.Active, receipt) || receipt.Pending != nil {
		return moduleupdate.ErrConflict
	}
	terminal := *u
	var outcome string
	switch receipt.Phase {
	case moduleupdate.Committed:
		if u.AbortRequired || old.Active.Pending == nil || old.Active.Pending.Action != moduleupdate.CommitNew {
			return moduleupdate.ErrConflict
		}
		terminal.Phase = plannedVerifying
		outcome = plannedCommit
	case moduleupdate.RolledBack:
		if old.Active.MutationStarted && (old.Active.Pending == nil || old.Active.Pending.Action != moduleupdate.CommitOld) {
			return moduleupdate.ErrConflict
		}
		terminal.Phase = plannedRollingBack
		outcome = plannedRollback
	default:
		return moduleupdate.ErrConflict
	}
	nextState := state
	nextState.PlannedUpdate = &terminal
	// Artifact/health/PID proof is read from the trusted live adapter again;
	// not accepted merely because generic journal claims Committed.
	_, e := finishResiliencePlannedUpdate(ctx, a.Plan, a.UID, nextState, id, outcome, a.Operator, a.Witness, save, a.Now())
	return e
}
