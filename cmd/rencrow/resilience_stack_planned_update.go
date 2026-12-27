package main

// Planned module updates are operator-directed, target-scoped transactions,
// not whole-stack recovery. This file owns the monitor's durable observation
// and baseline-adoption contract. The future protected owner broker must
// resolve an approved release from its root-owned policy and hold the existing
// stack transaction lock during writes. No caller-controlled command, path,
// privilege acquisition or live admin endpoint is introduced here.
import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"
)

const (
	resiliencePlannedSchema = "rencrow.launchd-module-update/v1"
	plannedPrepared         = "prepared"
	plannedApplying         = "applying"
	plannedVerifying        = "verifying"
	plannedRollingBack      = "rolling_back"
	plannedRecoveryRequired = "recovery_required"
	plannedCommit           = "committed"
	plannedRollback         = "rolled_back"
	plannedMaximumDuration  = 30 * time.Minute
)

var plannedOpaqueKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:+-]{0,127}$`)

// ProcessIdentity is an opaque, trusted identity of the actual started
// execution (e.g. a hash of PID/start identity). It is not a caller PID hint.
type resiliencePlannedProcess struct {
	PID                  int    `json:"pid"`
	ProcessIdentity      string `json:"process_identity,omitempty"`
	Loaded               bool   `json:"loaded"`
	Running              bool   `json:"running"`
	Disabled             bool   `json:"disabled"`
	IntentionallyStopped bool   `json:"intentionally_stopped,omitempty"`
}

type resiliencePlannedTarget struct {
	Label                     string `json:"label"`
	Domain                    string `json:"domain"`
	PreviousVersion           string `json:"previous_version"`
	PreviousArtifactSHA256    string `json:"previous_artifact_sha256"`
	PreviousExecutionIdentity string `json:"previous_execution_identity"`
	ExpectedVersion           string `json:"expected_version"`
	ExpectedArtifactSHA256    string `json:"expected_artifact_sha256"`
	ExpectedExecutionIdentity string `json:"expected_execution_identity"`
}

type resiliencePlannedUpdate struct {
	Schema              string                              `json:"schema"`
	OperationID         string                              `json:"operation_id"`
	ModuleID            string                              `json:"module_id"`
	ReleaseID           string                              `json:"release_id"`
	PlanSHA256          string                              `json:"plan_sha256"`
	PolicySHA256        string                              `json:"policy_sha256"`
	Phase               string                              `json:"phase"`
	StartedUnix         int64                               `json:"started_unix"`
	DeadlineUnix        int64                               `json:"deadline_unix"`
	Targets             []resiliencePlannedTarget           `json:"targets"`
	Baseline            map[string]resiliencePlannedProcess `json:"baseline"`
	ToleratedDependents []string                            `json:"tolerated_dependents,omitempty"`
	AbortRequired       bool                                `json:"abort_required,omitempty"`
	Incidents           []string                            `json:"incidents,omitempty"`
}

type resiliencePlannedWitness struct {
	Process           resiliencePlannedProcess `json:"process"`
	Version           string                   `json:"version"`
	ArtifactSHA256    string                   `json:"artifact_sha256"`
	ExecutionIdentity string                   `json:"execution_identity"`
}

type resiliencePlannedReceipt struct {
	OperationID   string                              `json:"operation_id"`
	ModuleID      string                              `json:"module_id"`
	ReleaseID     string                              `json:"release_id"`
	Outcome       string                              `json:"outcome"`
	CompletedUnix int64                               `json:"completed_unix"`
	Targets       map[string]resiliencePlannedWitness `json:"targets"`
	Incidents     []string                            `json:"incidents,omitempty"`
}

// Only the trusted, reviewed deployment adapter supplies live execution
// evidence. A healthy HTTP response or PID difference alone is insufficient.
type resiliencePlannedWitnessReader interface {
	ReadPlannedExecution(context.Context, resilienceStackService, bool) (resiliencePlannedWitness, error)
}

func validatePlannedProcess(p resiliencePlannedProcess) error {
	if p.PID < 0 || (p.Running && (!p.Loaded || p.PID <= 0 || !plannedOpaqueKey.MatchString(p.ProcessIdentity))) ||
		(!p.Running && (p.PID != 0 || p.ProcessIdentity != "")) ||
		((p.Disabled || p.IntentionallyStopped) && p.Running) {
		return errors.New("planned update has an invalid process baseline")
	}
	return nil
}

func validatePlannedTarget(t resiliencePlannedTarget) error {
	if _, ok := resilienceStackTargets[t.Label][t.Domain]; !ok {
		return errors.New("planned update target is not an allowlisted launchd service")
	}
	if !plannedOpaqueKey.MatchString(t.PreviousVersion) || !plannedOpaqueKey.MatchString(t.ExpectedVersion) ||
		!plannedOpaqueKey.MatchString(t.PreviousExecutionIdentity) || !plannedOpaqueKey.MatchString(t.ExpectedExecutionIdentity) ||
		!resilienceStackStateHashPattern.MatchString(t.PreviousArtifactSHA256) ||
		!resilienceStackStateHashPattern.MatchString(t.ExpectedArtifactSHA256) ||
		t.PreviousArtifactSHA256 == t.ExpectedArtifactSHA256 {
		return errors.New("planned update does not bind distinct reviewed artifacts and execution identities")
	}
	return nil
}

func validatePlannedUpdateFields(u *resiliencePlannedUpdate) error {
	if u == nil {
		return nil
	}
	if u.Schema != resiliencePlannedSchema || !plannedOpaqueKey.MatchString(u.OperationID) ||
		!plannedOpaqueKey.MatchString(u.ModuleID) || !plannedOpaqueKey.MatchString(u.ReleaseID) ||
		!resilienceStackStateHashPattern.MatchString(u.PlanSHA256) ||
		!resilienceStackStateHashPattern.MatchString(u.PolicySHA256) ||
		u.StartedUnix <= 0 || u.DeadlineUnix <= u.StartedUnix ||
		u.DeadlineUnix-u.StartedUnix > int64(plannedMaximumDuration/time.Second) ||
		len(u.Targets) == 0 || len(u.Baseline) == 0 {
		return errors.New("invalid protected planned update intent")
	}
	switch u.Phase {
	case plannedPrepared, plannedApplying, plannedVerifying, plannedRollingBack, plannedRecoveryRequired:
	default:
		return errors.New("invalid planned update phase")
	}
	if u.Phase == plannedRecoveryRequired && !u.AbortRequired {
		return errors.New("planned recovery requires explicit abort evidence")
	}
	if !u.AbortRequired && len(u.Incidents) != 0 {
		return errors.New("planned update incident without abort evidence")
	}
	seen := map[string]bool{}
	for label, baseline := range u.Baseline {
		if _, ok := resilienceStackTargets[label]; !ok {
			return errors.New("planned update baseline includes unknown service")
		}
		if err := validatePlannedProcess(baseline); err != nil {
			return err
		}
		// Only explicitly disabled non-targets may be non-running at admission.
		// This is not permission to start a deliberately stopped service.
		if !baseline.Running && !baseline.Disabled && !baseline.IntentionallyStopped {
			return errors.New("planned update baseline is not healthy or intentionally disabled")
		}
	}
	for _, target := range u.Targets {
		if err := validatePlannedTarget(target); err != nil {
			return err
		}
		baseline, ok := u.Baseline[target.Label]
		if seen[target.Label] || !ok || !baseline.Running || baseline.Disabled || baseline.IntentionallyStopped {
			return errors.New("planned update target duplicates or is intentionally stopped")
		}
		seen[target.Label] = true
	}
	dependentSeen := map[string]bool{}
	for _, label := range u.ToleratedDependents {
		base, ok := u.Baseline[label]
		if !ok || seen[label] || dependentSeen[label] || !base.Running {
			return errors.New("invalid approved dependent in planned update")
		}
		dependentSeen[label] = true
	}
	seen = map[string]bool{}
	for _, label := range u.Incidents {
		if _, ok := u.Baseline[label]; !ok || seen[label] {
			return errors.New("invalid planned update incident service")
		}
		seen[label] = true
	}
	return nil
}

func validatePlannedUpdateForPlan(u *resiliencePlannedUpdate, plan resilienceStackPlan, planHash string) error {
	if u == nil {
		return nil
	}
	if err := validatePlannedUpdateFields(u); err != nil {
		return err
	}
	if u.PlanSHA256 != planHash || len(u.Baseline) != len(plan.Services) {
		return errors.New("planned update belongs to a different or incomplete launchd plan")
	}
	domains := make(map[string]string, len(plan.Services))
	for _, service := range plan.Services {
		domains[service.Label] = service.Domain
		if _, ok := u.Baseline[service.Label]; !ok {
			return errors.New("planned update baseline does not cover the approved launchd plan")
		}
	}
	for _, target := range u.Targets {
		if domains[target.Label] != target.Domain {
			return errors.New("planned update target domain differs from approved launchd plan")
		}
	}
	affected := plannedDependentServices(plan, targetSet(u))
	for _, label := range u.ToleratedDependents {
		if !affected[label] {
			return errors.New("approved dependent is unrelated to planned target graph")
		}
	}
	return nil
}

func validatePlannedReceipt(receipt *resiliencePlannedReceipt) error {
	if receipt == nil {
		return nil
	}
	if !plannedOpaqueKey.MatchString(receipt.OperationID) || !plannedOpaqueKey.MatchString(receipt.ModuleID) ||
		!plannedOpaqueKey.MatchString(receipt.ReleaseID) || receipt.CompletedUnix <= 0 ||
		(receipt.Outcome != plannedCommit && receipt.Outcome != plannedRollback) || len(receipt.Targets) == 0 {
		return errors.New("invalid planned update terminal receipt")
	}
	seenIncidents := map[string]bool{}
	for _, label := range receipt.Incidents {
		if _, ok := resilienceStackTargets[label]; !ok || seenIncidents[label] {
			return errors.New("invalid terminal planned update incident")
		}
		seenIncidents[label] = true
	}
	for label, witness := range receipt.Targets {
		if _, ok := resilienceStackTargets[label]; !ok || !witness.Process.Running || !validPlannedWitness(witness) {
			return errors.New("invalid verified target in planned update receipt")
		}
	}
	return nil
}

func samePlannedProcess(p resiliencePlannedProcess, snapshot resilienceStackSnapshot) bool {
	return p.PID == snapshot.PID && p.Loaded == snapshot.Loaded && p.Running == snapshot.Running && p.Disabled == snapshot.Disabled
}

func validPlannedWitness(w resiliencePlannedWitness) bool {
	return validatePlannedProcess(w.Process) == nil && w.Process.Running &&
		plannedOpaqueKey.MatchString(w.Version) && plannedOpaqueKey.MatchString(w.ExecutionIdentity) &&
		resilienceStackStateHashPattern.MatchString(w.ArtifactSHA256)
}

func targetSet(u *resiliencePlannedUpdate) map[string]resiliencePlannedTarget {
	targets := make(map[string]resiliencePlannedTarget, len(u.Targets))
	for _, t := range u.Targets {
		targets[t.Label] = t
	}
	return targets
}

func plannedDependentServices(plan resilienceStackPlan, targets map[string]resiliencePlannedTarget) map[string]bool {
	// Plan validation makes this iteration topological. A transient readiness
	// failure of a running, same-PID dependent may be explained by the target;
	// a non-target PID change is NEVER an expected update transition.
	affected := make(map[string]bool, len(plan.Services))
	for _, service := range plan.Services {
		if _, ok := targets[service.Label]; ok {
			affected[service.Label] = true
		}
		for _, dependency := range service.Dependencies {
			affected[service.Label] = affected[service.Label] || affected[dependency]
		}
	}
	return affected
}

// Observe the active plan under the root monitor's existing shared lock.
// Never bootout/bootstrap, never accept a candidate PID as its health proof,
// and never silently reset the old CORE baseline. An unrelated incident is
// recorded immediately for the update owner to stop/rollback the target;
// ordinary recovery resumes after a verified terminal reconciliation.
func observeResiliencePlannedUpdate(ctx context.Context, plan resilienceStackPlan, state resilienceStackState, snapshots map[string]resilienceStackSnapshot, operator resilienceStackOperator, store resilienceStackStateStore, now time.Time) (resilienceStackResult, error) {
	u := state.PlannedUpdate
	if u == nil || store == nil {
		return resilienceStackResult{}, errors.New("planned update observation requires durable ownership")
	}
	targets := targetSet(u)
	dependents := make(map[string]bool, len(u.ToleratedDependents))
	for _, label := range u.ToleratedDependents {
		dependents[label] = true
	}
	result := resilienceStackResult{Action: "planned-update", Reason: "target-scoped planned update", UpdateOperation: u.OperationID, CorePID: snapshots["com.rencrow.core"].PID}
	incidents := make(map[string]bool)
	for _, label := range u.Incidents {
		incidents[label] = true
	}
	for _, service := range plan.Services {
		label := service.Label
		snapshot := snapshots[label]
		before := u.Baseline[label]
		_, isTarget := targets[label]
		if isTarget {
			result.Updating = append(result.Updating, label)
			if snapshot.Disabled || (u.Phase == plannedPrepared && !samePlannedProcess(before, snapshot)) {
				incidents[label] = true
			}
			if validateResilienceStackProcessSnapshot(snapshot) != nil || operator.Readiness(ctx, service) != nil {
				result.Degraded = append(result.Degraded, label)
				if u.Phase == plannedPrepared {
					incidents[label] = true
				}
			}
			continue
		}
		// Intentional disabled non-targets remain untouched; their exact
		// registered/stopped snapshot must still agree with admission.
		if !samePlannedProcess(before, snapshot) {
			incidents[label] = true
			result.Degraded = append(result.Degraded, label)
			continue
		}
		if before.Disabled || before.IntentionallyStopped {
			continue
		}
		if validateResilienceStackProcessSnapshot(snapshot) != nil || operator.Readiness(ctx, service) != nil {
			result.Degraded = append(result.Degraded, label)
			if dependents[label] && u.Phase != plannedPrepared {
				result.DependentDegraded = append(result.DependentDegraded, label)
			} else {
				incidents[label] = true
			}
		}
	}
	for _, service := range plan.Services {
		if incidents[service.Label] {
			result.UpdateIncidents = append(result.UpdateIncidents, service.Label)
		}
	}
	expired := now.Unix() >= u.DeadlineUnix || now.Unix()+30 < u.StartedUnix
	if u.AbortRequired || len(incidents) > 0 || expired || u.Phase == plannedRecoveryRequired {
		result.Action = "planned-update-recovery-required"
		if expired {
			result.Reason = "planned update deadline exceeded; preserve target recovery evidence"
		} else {
			result.Reason = "planned update interrupted; reconcile target before ordinary incident recovery"
		}
		next := *u
		next.AbortRequired = true
		next.Incidents = append([]string(nil), result.UpdateIncidents...)
		// Avoid repeated state fsyncs for an already recorded incident.
		if !u.AbortRequired || !equalPlannedLabels(u.Incidents, next.Incidents) {
			state.PlannedUpdate = &next
			if err := store.Save(state); err != nil {
				return result, fmt.Errorf("record planned update abort before another mutation: %w", err)
			}
		}
	}
	return result, nil
}

func equalPlannedLabels(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func plannedTargetMatches(t resiliencePlannedTarget, w resiliencePlannedWitness, old bool) bool {
	if !validPlannedWitness(w) {
		return false
	}
	if old {
		return w.Version == t.PreviousVersion && w.ArtifactSHA256 == t.PreviousArtifactSHA256 && w.ExecutionIdentity == t.PreviousExecutionIdentity
	}
	return w.Version == t.ExpectedVersion && w.ArtifactSHA256 == t.ExpectedArtifactSHA256 && w.ExecutionIdentity == t.ExpectedExecutionIdentity
}

// beginResiliencePlannedUpdate is an INTERNAL root-owner boundary, not a
// public API. The protected broker must authenticate its independent owner
// and resolve the intent from the root-owned approved release catalog BEFORE
// calling; the caller must hold acquireResilienceStackLock(). These functions
// do not grant root, modify binaries, or start any job by themselves.
func beginResiliencePlannedUpdate(ctx context.Context, plan resilienceStackPlan, uid int, state resilienceStackState, intent resiliencePlannedUpdate, operator resilienceStackOperator, witnessReader resiliencePlannedWitnessReader, store resilienceStackStateStore, now time.Time) (resilienceStackState, error) {
	if uid != 0 || store == nil || witnessReader == nil || state.PlannedUpdate != nil || state.PendingPlanSHA256 != "" || state.CorePID <= 0 {
		return state, errors.New("planned update requires exclusive authorized system-owner admission")
	}
	if err := validateResilienceStackStateFields(state); err != nil {
		return state, err
	}
	if state.LastPlannedUpdate != nil && state.LastPlannedUpdate.OperationID == intent.OperationID {
		return state, errors.New("planned update operation was already finalized")
	}
	if intent.Phase != plannedPrepared || intent.AbortRequired || len(intent.Incidents) != 0 || now.Unix() < intent.StartedUnix || now.Unix() >= intent.DeadlineUnix {
		return state, errors.New("planned update did not begin in its reviewed prepared window")
	}
	if err := validateResilienceStackPlanForOperator(plan, operator); err != nil {
		return state, err
	}
	hash, err := resilienceStackPlanSHA256(plan)
	if err != nil {
		return state, err
	}
	if err := validatePlannedUpdateForPlan(&intent, plan, hash); err != nil {
		return state, err
	}
	if intent.Baseline["com.rencrow.core"].PID != state.CorePID {
		return state, errors.New("CORE incident must be resolved before planned update")
	}
	targets := targetSet(&intent)
	for _, service := range plan.Services {
		if err := operator.ValidateTarget(ctx, service); err != nil {
			return state, err
		}
		snapshot, err := operator.Inspect(ctx, service)
		if err != nil {
			return state, err
		}
		before := intent.Baseline[service.Label]
		if !samePlannedProcess(before, snapshot) {
			return state, errors.New("planned update baseline no longer matches")
		}
		if before.Disabled || before.IntentionallyStopped {
			continue
		}
		if err := operator.Readiness(ctx, service); err != nil {
			return state, err
		}
		target, isTarget := targets[service.Label]
		w, err := witnessReader.ReadPlannedExecution(ctx, service, isTarget)
		if err != nil {
			return state, err
		}
		if w.Process != before || (isTarget && !plannedTargetMatches(target, w, true)) {
			return state, errors.New("planned update old execution or artifact identity differs")
		}
	}
	next := state
	// Copy input collections so caller mutation cannot alter a handed-off plan.
	intent.Targets = append([]resiliencePlannedTarget(nil), intent.Targets...)
	intent.ToleratedDependents = append([]string(nil), intent.ToleratedDependents...)
	baseline := make(map[string]resiliencePlannedProcess, len(intent.Baseline))
	for k, v := range intent.Baseline {
		baseline[k] = v
	}
	intent.Baseline = baseline
	next.PlannedUpdate = &intent
	if err := store.Save(next); err != nil {
		return state, err
	}
	return next, nil
}

func advanceResiliencePlannedUpdate(state resilienceStackState, uid int, operationID, phase string, store resilienceStackStateStore, now time.Time) (resilienceStackState, error) {
	u := state.PlannedUpdate
	if uid != 0 || store == nil || u == nil || operationID != u.OperationID {
		return state, errors.New("planned update owner or operation differs")
	}
	if (phase == plannedApplying || phase == plannedVerifying) && (now.Unix() < u.StartedUnix || now.Unix() >= u.DeadlineUnix) {
		return state, errors.New("planned update admission window expired")
	}
	allowed := (u.Phase == plannedPrepared && phase == plannedApplying) ||
		(u.Phase == plannedApplying && phase == plannedVerifying) ||
		((u.Phase == plannedPrepared || u.Phase == plannedApplying || u.Phase == plannedVerifying || u.Phase == plannedRecoveryRequired) && phase == plannedRollingBack) ||
		(u.Phase == plannedRollingBack && phase == plannedRecoveryRequired)
	if !allowed || (u.AbortRequired && phase != plannedRollingBack && phase != plannedRecoveryRequired) {
		return state, errors.New("planned update phase transition refused")
	}
	next := *u
	next.Phase = phase
	if phase == plannedRecoveryRequired {
		next.AbortRequired = true
	}
	result := state
	result.PlannedUpdate = &next
	if err := store.Save(result); err != nil {
		return state, err
	}
	return result, nil
}

// The verified target-only update/rollback transaction calls finish under
// the monitor lock. Successful commit requires every unaffected execution
// identity to be unchanged and ready. For rollback after an INDEPENDENT
// fault, preserve its evidence and old non-target CORE baseline so ordinary
// recovery can handle the genuine incident as soon as the target is safe.
func finishResiliencePlannedUpdate(ctx context.Context, plan resilienceStackPlan, uid int, state resilienceStackState, operationID, outcome string, operator resilienceStackOperator, witnessReader resiliencePlannedWitnessReader, store resilienceStackStateStore, now time.Time) (resilienceStackState, error) {
	u := state.PlannedUpdate
	if uid != 0 || store == nil || witnessReader == nil || u == nil || u.OperationID != operationID {
		return state, errors.New("planned update owner or operation differs")
	}
	commit := outcome == plannedCommit
	if (commit && (u.Phase != plannedVerifying || u.AbortRequired || now.Unix() < u.StartedUnix || now.Unix() >= u.DeadlineUnix)) || (!commit && (outcome != plannedRollback || u.Phase != plannedRollingBack)) {
		return state, errors.New("planned update outcome is not authorized in current phase")
	}
	if err := validateResilienceStackPlanForOperator(plan, operator); err != nil {
		return state, err
	}
	hash, err := resilienceStackPlanSHA256(plan)
	if err != nil {
		return state, err
	}
	if err := validatePlannedUpdateForPlan(u, plan, hash); err != nil {
		return state, err
	}
	targets := targetSet(u)
	next := state
	receipt := &resiliencePlannedReceipt{OperationID: u.OperationID, ModuleID: u.ModuleID, ReleaseID: u.ReleaseID, Outcome: outcome, CompletedUnix: now.Unix(), Targets: map[string]resiliencePlannedWitness{}}
	incidents := map[string]bool{}
	for _, l := range u.Incidents {
		incidents[l] = true
	}
	for _, service := range plan.Services {
		label := service.Label
		target, isTarget := targets[label]
		if err := operator.ValidateTarget(ctx, service); err != nil {
			return state, err
		}
		snapshot, err := operator.Inspect(ctx, service)
		if err != nil {
			return state, err
		}
		before := u.Baseline[label]
		if !isTarget {
			preserved := samePlannedProcess(before, snapshot)
			if preserved && !before.Disabled && !before.IntentionallyStopped {
				w, e := witnessReader.ReadPlannedExecution(ctx, service, false)
				preserved = e == nil && w.Process == before && operator.Readiness(ctx, service) == nil
			}
			if !preserved {
				if commit {
					return state, errors.New("non-target service changed during planned update")
				}
				incidents[label] = true
			}
			continue
		}
		if err := validateResilienceStackProcessSnapshot(snapshot); err != nil {
			return state, err
		}
		if err := operator.Readiness(ctx, service); err != nil {
			return state, err
		}
		w, err := witnessReader.ReadPlannedExecution(ctx, service, true)
		if err != nil {
			return state, err
		}
		if !samePlannedProcess(w.Process, snapshot) || !plannedTargetMatches(target, w, !commit) {
			return state, errors.New("planned target actual execution/artifact did not verify")
		}
		if commit && (w.Process.PID == before.PID || w.Process.ProcessIdentity == before.ProcessIdentity) {
			return state, errors.New("planned target did not start a new verified execution")
		}
		receipt.Targets[label] = w
		if label == "com.rencrow.core" {
			next.CorePID = w.Process.PID
		}
	}
	for _, svc := range plan.Services {
		if incidents[svc.Label] {
			receipt.Incidents = append(receipt.Incidents, svc.Label)
		}
	}
	if err := validatePlannedReceipt(receipt); err != nil {
		return state, err
	}
	next.LastPlannedUpdate = receipt
	next.PlannedUpdate = nil
	if err := store.Save(next); err != nil {
		return state, err
	}
	return next, nil
}
