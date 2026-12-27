package moduleupdate

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Controller has no default authority, journal or executor. Production wiring
// is deliberately separate; only a verified root-owned implementation is valid.
type Controller struct {
	Authority Authority
	Store     Store
	Executor  Executor
	Budget    time.Duration
}

func (c Controller) lock(ctx context.Context) (func(), Manifest, error) {
	if c.Authority == nil || c.Store == nil || c.Executor == nil || c.Budget <= 0 || c.Budget > 10*time.Minute {
		return nil, Manifest{}, ErrDenied
	}
	if err := c.Authority.Authorize(ctx); err != nil {
		return nil, Manifest{}, ErrDenied
	}
	release, err := c.Authority.TryLock(ctx)
	if err != nil {
		return nil, Manifest{}, err
	}
	if release == nil {
		return nil, Manifest{}, ErrDenied
	}
	m, err := c.Authority.TrustedManifest(ctx)
	if err != nil || m.validate() != nil {
		release()
		return nil, Manifest{}, ErrDenied
	}
	return release, m, nil
}

func (c Controller) persist(ctx context.Context, j *Journal) error {
	expected := j.Revision
	if expected == ^uint64(0) {
		return ErrConflict
	}
	j.Revision++
	if err := c.Store.CompareSwap(ctx, expected, *j); err != nil {
		return fmt.Errorf("%w: %v", ErrConflict, err)
	}
	return nil
}
func (c Controller) Begin(ctx context.Context, r Request) (Record, error) {
	if !requestValid(r) {
		return Record{}, ErrInvalid
	}
	unlock, m, err := c.lock(ctx)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	j, err := c.Store.Load(ctx)
	if err != nil {
		return Record{}, err
	}
	if old, exists := j.Completed[r.OperationID]; exists {
		if old.Plan.Request != r {
			return Record{}, ErrConflict
		}
		return old, nil
	}
	if j.Active != nil {
		if j.Active.Plan.Request == r {
			return *j.Active, ErrRecovery
		}
		return *j.Active, ErrBusy
	}
	baseline, err := c.Executor.Observe(ctx, m)
	if err != nil {
		return Record{}, err
	}
	plan, err := makePlan(m, r, baseline, time.Now().UTC(), c.Budget)
	if err != nil {
		return Record{}, err
	}
	planSHA, err := manifestSHA(plan)
	if err != nil {
		return Record{}, err
	}
	j.Active = &Record{Plan: plan, PlanSHA256: planSHA, LastWitness: baseline, Phase: Prepared}
	if err := c.persist(ctx, &j); err != nil {
		return Record{}, err
	}
	runCtx, cancel := context.WithDeadline(ctx, plan.Deadline)
	defer cancel()
	return c.run(runCtx, m, &j)
}

// Recover is an explicit, owner-authorized operation on the exact existing
// request. Never replay an uncertain mutation. First establish a terminal
// outcome from the trusted executor, otherwise retain the durable hold.
func (c Controller) Recover(ctx context.Context, r Request) (Record, error) {
	if !requestValid(r) {
		return Record{}, ErrInvalid
	}
	unlock, m, err := c.lock(ctx)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	j, err := c.Store.Load(ctx)
	if err != nil {
		return Record{}, err
	}
	if old, ok := j.Completed[r.OperationID]; ok {
		if old.Plan.Request != r {
			return Record{}, ErrConflict
		}
		return old, nil
	}
	if j.Active == nil || j.Active.Plan.Request != r {
		return Record{}, ErrDenied
	}
	a := j.Active
	if !validRecord(m, *a) {
		return *a, ErrRecovery
	}
	actual, err := c.observeStable(ctx, m, a.Plan, a.MutationStarted)
	if err != nil {
		return c.hold(&j, "unrelated service changed or unavailable")
	}
	// Recovery gets a new bounded, owner-authorized execution window. The
	// original immutable plan/deadline is retained for audit.
	a.RecoveryDeadline = time.Now().UTC().Add(c.Budget)
	runCtx, cancel := context.WithDeadline(ctx, a.RecoveryDeadline)
	defer cancel()
	if err := c.persist(runCtx, &j); err != nil {
		return *a, err
	}
	if a.Pending != nil {
		pending := *a.Pending
		outcome, err := c.Executor.ResolvePending(runCtx, a.Plan, pending)
		if err != nil || outcome == Unknown {
			return c.hold(&j, "pending action cannot be proven terminal")
		}
		switch outcome {
		case Applied:
			actual, err := c.observeStable(runCtx, m, a.Plan, a.MutationStarted)
			if err != nil || !unchangedExcept(a.Plan, a.MutationStarted, a.LastWitness, actual, pending.ServiceID) || !stepVerified(a.Plan, pending, a.Undo, actual) {
				return c.hold(&j, "pending action has no exact verified result")
			}
			a.LastWitness = actual
			a.Pending = nil
			a.Next++
			if pending.Action == CommitNew || pending.Action == CommitOld {
				return c.finish(runCtx, &j, actual)
			}
		case NotApplied:
			actual, err = c.observeStable(runCtx, m, a.Plan, a.MutationStarted)
			if err != nil || !unchangedExcept(a.Plan, a.MutationStarted, a.LastWitness, actual, "") {
				return c.hold(&j, "not-applied receipt disagrees with witness")
			}
			// A proof of NOT applied permits the exact rollback step to be attempted
			// later. The forward step is never replayed by recovery.
			a.Pending = nil
		default:
			return c.hold(&j, "invalid pending action receipt")
		}
		if err := c.persist(runCtx, &j); err != nil {
			return *a, err
		}
	}
	actual, err = c.observeStable(runCtx, m, a.Plan, a.MutationStarted)
	if err != nil || !unchangedExcept(a.Plan, a.MutationStarted, a.LastWitness, actual, "") {
		return c.hold(&j, "current witness differs from last verified result")
	}
	if !a.Undo {
		if !a.MutationStarted {
			actual, err := c.observeStable(runCtx, m, a.Plan, a.MutationStarted)
			if err != nil || !unchangedTargets(a.Plan, actual) {
				return c.hold(&j, "target baseline no longer matches")
			}
			a.Undo = true
			return c.finish(runCtx, &j, actual)
		}
		a.Undo = true
		a.Next = 0
	}
	a.Phase = RollingBack
	a.Reason = ""
	if err := c.persist(runCtx, &j); err != nil {
		return *a, err
	}
	return c.run(runCtx, m, &j)
}

func validRecord(m Manifest, a Record) bool {
	// Validate all persisted selectors, artifact identities and dependency order
	// against the current trusted manifest, not an arbitrary journal payload.
	p := a.Plan
	sha, err := manifestSHA(p)
	if err != nil || sha != a.PlanSHA256 {
		return false
	}
	rebuilt, err := makePlan(m, p.Request, p.Baseline, p.StartedAt, p.Deadline.Sub(p.StartedAt))
	if err != nil {
		return false
	}
	got, _ := manifestSHA(m)
	if got != p.ManifestSHA256 || p.Domain != rebuilt.Domain || len(p.Services) != len(rebuilt.Services) || len(p.Artifacts) != len(rebuilt.Artifacts) || len(p.TransientDependents) != len(rebuilt.TransientDependents) {
		return false
	}
	for i, id := range p.TransientDependents {
		if id != rebuilt.TransientDependents[i] {
			return false
		}
	}
	for i, s := range p.Services {
		v := rebuilt.Services[i]
		if s.ID != v.ID || s.Domain != v.Domain || s.ModuleID != v.ModuleID || s.IntentionallyStopped != v.IntentionallyStopped || len(s.DependsOn) != len(v.DependsOn) || len(s.ToleratesProviderRestart) != len(v.ToleratesProviderRestart) {
			return false
		}
		for n, d := range s.ToleratesProviderRestart {
			if d != v.ToleratesProviderRestart[n] {
				return false
			}
		}
		for n, d := range s.DependsOn {
			if d != v.DependsOn[n] {
				return false
			}
		}
	}
	for k, v := range p.Artifacts {
		if rebuilt.Artifacts[k] != v {
			return false
		}
	}
	if a.Phase != Prepared && a.Phase != Applying && a.Phase != RecoveryRequired && a.Phase != RollingBack {
		return false
	}
	sequence := steps(p, a.Undo)
	if len(a.LastWitness) != len(p.Baseline) {
		return false
	}
	for id := range p.Baseline {
		if w, ok := a.LastWitness[id]; !ok || !w.Known {
			return false
		}
	}
	if a.Next < 0 || a.Next >= len(sequence) {
		return false
	}
	if a.Pending != nil && *a.Pending != sequence[a.Next] {
		return false
	}
	return true
}
func (c Controller) run(ctx context.Context, m Manifest, j *Journal) (Record, error) {
	a := j.Active
	if !validRecord(m, *a) || a.Pending != nil {
		return c.hold(j, "invalid or unresolved durable operation")
	}
	sequence := steps(a.Plan, a.Undo)
	for a.Next < len(sequence) {
		if err := ctx.Err(); err != nil {
			return c.hold(j, "execution deadline or cancellation")
		}
		step := sequence[a.Next]
		observed, err := c.observeStable(ctx, m, a.Plan, a.MutationStarted)
		if step.Action == CommitNew || step.Action == CommitOld {
			for err == nil && unchangedExcept(a.Plan, a.MutationStarted, a.LastWitness, observed, "") && allReady(a.Plan, a.Undo, observed) && !dependentsReady(a.Plan, observed) {
				timer := time.NewTimer(50 * time.Millisecond)
				select {
				case <-ctx.Done():
					timer.Stop()
					return c.hold(j, "declared dependent did not recover before deadline")
				case <-timer.C:
				}
				observed, err = c.observeStable(ctx, m, a.Plan, a.MutationStarted)
			}
		}
		if err != nil || !unchangedExcept(a.Plan, a.MutationStarted, a.LastWitness, observed, "") || !stepPrecondition(a.Plan, step, a.Undo, observed) {
			return c.hold(j, "step precondition failed")
		}
		if a.Undo {
			a.Phase = RollingBack
		} else {
			a.Phase = Applying
		}
		if step.Action != Backup {
			a.MutationStarted = true
		}
		// Persist exact mutation intent before invoking any effect.
		a.Pending = &step
		if err := c.persist(ctx, j); err != nil {
			return *a, err
		}
		if err := c.Executor.Apply(ctx, a.Plan, step); err != nil {
			return c.hold(j, "action result uncertain")
		}
		observed, err = c.observeStable(ctx, m, a.Plan, a.MutationStarted)
		if err != nil || !unchangedExcept(a.Plan, a.MutationStarted, a.LastWitness, observed, step.ServiceID) || !stepVerified(a.Plan, step, a.Undo, observed) {
			return c.hold(j, "postcondition not verified")
		}
		a.LastWitness = observed
		a.Pending = nil
		a.Next++
		if step.Action == CommitNew || step.Action == CommitOld {
			return c.finish(ctx, j, observed)
		}
		if err := c.persist(ctx, j); err != nil {
			return *a, err
		}
	}
	return c.hold(j, "unexpected sequence end")
}

// A failed attempt to publish the more specific hold never clears durable
// intent: the last successful CAS contains the pending action or phase.
// Use a bounded cancellation-independent context to preserve the receipt.
func (c Controller) hold(j *Journal, reason string) (Record, error) {
	a := j.Active
	a.Phase = RecoveryRequired
	a.Reason = reason
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.persist(ctx, j); err != nil {
		return *a, errors.Join(ErrRecovery, err)
	}
	return *a, ErrRecovery
}
func (c Controller) finish(ctx context.Context, j *Journal, observed map[string]Witness) (Record, error) {
	a := j.Active
	if a.Undo {
		a.Phase = RolledBack
	} else {
		a.Phase = Committed
	}
	a.Pending = nil
	a.Result = observed
	a.Reason = ""
	if j.Completed == nil {
		j.Completed = map[string]Record{}
	}
	result := *a
	j.Completed[a.Plan.Request.OperationID] = result
	j.Active = nil
	if err := c.persist(ctx, j); err != nil {
		result.Phase = RecoveryRequired
		return result, errors.Join(ErrRecovery, err)
	}
	return result, nil
}
func (c Controller) observeStable(ctx context.Context, m Manifest, p Plan, allowTransient bool) (map[string]Witness, error) {
	observed, err := c.Executor.Observe(ctx, m)
	if err != nil || len(observed) != len(p.Baseline) {
		return nil, ErrRecovery
	}
	for id, old := range p.Baseline {
		w, ok := observed[id]
		if !ok || !w.Known {
			return nil, ErrRecovery
		}
		if _, target := p.Artifacts[id]; !target && !same(w, old) && !(allowTransient && permitsHealthChange(p, id, old, w)) {
			return nil, ErrRecovery
		}
	}
	return observed, nil
}
func stopped(w Witness) bool {
	return w.Known && !w.Running && !w.Healthy && w.PID == 0 && w.Epoch == ""
}
func expected(p Plan, id string, undo bool) Identity {
	if undo {
		return p.Baseline[id].Identity
	}
	return p.Artifacts[id].Identity
}
func unchangedTargets(p Plan, observed map[string]Witness) bool {
	for id := range p.Artifacts {
		if !same(observed[id], p.Baseline[id]) {
			return false
		}
	}
	return true
}
func allReady(p Plan, undo bool, observed map[string]Witness) bool {
	for id := range p.Artifacts {
		w := observed[id]
		if !healthy(w) || w.Identity != expected(p, id, undo) {
			return false
		}
	}
	return true
}
func stepPrecondition(p Plan, s Step, undo bool, observed map[string]Witness) bool {
	w := observed[s.ServiceID]
	switch s.Action {
	case Backup:
		return unchangedTargets(p, observed)
	case Stop:
		if undo {
			return stopped(w) || (w.Known && w.Running && w.PID > 0 && w.Epoch != "" && (w.Identity == p.Baseline[s.ServiceID].Identity || w.Identity == p.Artifacts[s.ServiceID].Identity))
		}
		return same(w, p.Baseline[s.ServiceID])
	case Install, Restore:
		return stopped(w)
	case Start:
		return stopped(w) && w.Identity == expected(p, s.ServiceID, undo)
	case CommitNew, CommitOld:
		return allReady(p, undo, observed) && dependentsReady(p, observed)
	}
	return false
}
func stepVerified(p Plan, s Step, undo bool, observed map[string]Witness) bool {
	w := observed[s.ServiceID]
	switch s.Action {
	case Backup:
		return unchangedTargets(p, observed)
	case Stop:
		return stopped(w)
	case Install, Restore:
		return stopped(w) && w.Identity == expected(p, s.ServiceID, undo)
	case Start:
		return healthy(w) && w.Identity == expected(p, s.ServiceID, undo)
	case CommitNew, CommitOld:
		return allReady(p, undo, observed) && dependentsReady(p, observed)
	}
	return false
}

// One service operation must not change the PID, epoch, install identity or
// health of any other service, including siblings in the same target module.
func unchangedExcept(p Plan, allowTransient bool, previous, current map[string]Witness, exempt string) bool {
	if len(previous) != len(current) {
		return false
	}
	for id, before := range previous {
		after, ok := current[id]
		if !ok || (id != exempt && after != before && !(allowTransient && permitsHealthChange(p, id, before, after))) {
			return false
		}
	}
	return true
}

// Only the healthy bit can differ, and only for a running explicitly
// approved non-target. PID, birth epoch, artifact identity and known/running
// state remain exact. A missing observation is never tolerated.
func permitsHealthChange(p Plan, id string, before, after Witness) bool {
	approved := false
	for _, dependent := range p.TransientDependents {
		if dependent == id {
			approved = true
			break
		}
	}
	if !approved || !before.Known || !after.Known || !before.Running || !after.Running || before.PID <= 0 || before.Epoch == "" {
		return false
	}
	after.Healthy = before.Healthy
	return before == after
}
func dependentsReady(p Plan, observed map[string]Witness) bool {
	for _, id := range p.TransientDependents {
		if !same(observed[id], p.Baseline[id]) || !healthy(observed[id]) {
			return false
		}
	}
	return true
}
