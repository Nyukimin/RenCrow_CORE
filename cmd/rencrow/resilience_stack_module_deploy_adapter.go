package main

// Platform wiring for the moduleupdate deployment executor. It deliberately
// reuses the existing launchd allowlist/operator and the protected monitor
// journal instead of constructing a command from the module-update request.
// The installed artifact registry, live image witness, ingress owner and
// terminal-effect authority must be established by a reviewed installation.
import (
	"context"
	"reflect"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

// A separately protected deployment catalog must supply open directory fds
// and an admitted EcoSystem build record. It never takes an arbitrary path
// from the owner request. Root-owned immutable executable storage is required
// by DeploymentExecutor; user-writable legacy paths are not silently trusted.
type resilienceModuleArtifactRegistry interface {
	OpenAdoptedFiles(context.Context, moduleupdate.Plan, moduleupdate.LaunchBinding) (moduleupdate.DeploymentFiles, error)
	AuthorizeRelease(context.Context, moduleupdate.Request) error
}
type resilienceModuleExecutionEvidence interface {
	// Compare the real loaded image, process birth identity and exact build
	// against the protected install registry. A stopped witness also needs
	// independent verified installed artifact identity. No HTTP-only witness.
	ObserveExecution(context.Context, moduleupdate.LaunchBinding, resilienceStackSnapshot) (moduleupdate.Witness, error)
}
type resilienceModuleDrainEvidence interface {
	// Close ingress for this exact launch target and prove accepted work is
	// durably terminal or checkpointed. This service-owned authority is not
	// implemented by simply reading a zero active-request counter.
	DrainExactTarget(context.Context, moduleupdate.Plan, moduleupdate.LaunchBinding) error
	// Prove exact Pending effect terminal/non-applied using the real owner
	// of that effect. If unavailable, return Unknown; never infer from HTTP.
	ProveExactTerminal(context.Context, moduleupdate.Plan, moduleupdate.Step) (moduleupdate.Outcome, error)
	// Verify that checkpoint/requeue and ingress restoration are complete for
	// the exact commit direction. Atomic monitor receipt is still committed by
	// the shared journal, not this callback.
	VerifyFinalIngress(context.Context, moduleupdate.Plan, moduleupdate.Step) error
}

type resilienceModulePostCommitRelease interface {
	ReleaseAfterCommit(context.Context, moduleupdate.Record) error
}

type resilienceModuleDeploymentFactory struct {
	registry         resilienceModuleArtifactRegistry
	evidence         resilienceModuleExecutionEvidence
	drain            resilienceModuleDrainEvidence
	artifactVerifier moduleupdate.ArtifactVerifier
}

func (f resilienceModuleDeploymentFactory) PrepareModuleExecutor(ctx context.Context, p resilienceModuleBrokerPolicy, s *resilienceModuleJournalStore, req moduleupdate.Request) (moduleupdate.Executor, error) {
	_, releaseReady := f.drain.(resilienceModulePostCommitRelease)
	if ctx.Err() != nil || s == nil || f.registry == nil || f.evidence == nil || f.drain == nil || f.artifactVerifier == nil || !releaseReady {
		return nil, moduleupdate.ErrDenied
	}
	if err := f.registry.AuthorizeRelease(ctx, req); err != nil {
		return nil, err
	}
	catalog := resilienceModuleCatalog{policy: s, registry: f.registry}
	launcher := resilienceModuleLauncher{catalog: catalog, evidence: f.evidence}
	s.Witness = launcher
	_, mh, _, e := s.boundPolicy()
	if e != nil {
		return nil, e
	}
	ph, e := jsonSHA256(p.Manifest)
	if e != nil || ph != mh || !reflect.DeepEqual(p.Bindings, s.Bindings) {
		return nil, moduleupdate.ErrDenied
	}
	// The monitor's final/live evidence and the executor must share the
	// independently verified physical witness (no separate fake Ready path).
	if s.Witness == nil {
		return nil, moduleupdate.ErrDenied
	}
	guard := resilienceModuleGuard{store: s, drain: f.drain}
	return &moduleupdate.DeploymentExecutor{Catalog: catalog, Launcher: launcher, Guard: guard, ArtifactVerifier: f.artifactVerifier}, nil
}

type resilienceModuleCatalog struct {
	policy   *resilienceModuleJournalStore
	registry resilienceModuleArtifactRegistry
}

func (c resilienceModuleCatalog) Service(ctx context.Context, s moduleupdate.Service) (moduleupdate.LaunchBinding, error) {
	if ctx.Err() != nil {
		return moduleupdate.LaunchBinding{}, ctx.Err()
	}
	known, ok := c.policy.Manifest.Services[s.ID]
	if !ok || !reflect.DeepEqual(s, known) {
		return moduleupdate.LaunchBinding{}, moduleupdate.ErrDenied
	}
	mapped, _, _, e := c.policy.boundPolicy()
	if e != nil {
		return moduleupdate.LaunchBinding{}, e
	}
	svc, ok := mapped[s.ID]
	if !ok {
		return moduleupdate.LaunchBinding{}, moduleupdate.ErrDenied
	}
	return moduleupdate.LaunchBinding{ServiceID: s.ID, LogicalDomain: s.Domain, Label: svc.Label, Domain: svc.Domain, PlistPath: svc.PlistPath}, nil
}
func (c resilienceModuleCatalog) inPlan(ctx context.Context, b moduleupdate.LaunchBinding) (resilienceStackService, error) {
	known, ok := c.policy.Manifest.Services[b.ServiceID]
	if !ok {
		return resilienceStackService{}, moduleupdate.ErrDenied
	}
	v, e := c.Service(ctx, known)
	if e != nil || v != b {
		return resilienceStackService{}, moduleupdate.ErrDenied
	}
	for _, svc := range c.policy.Plan.Services {
		if svc.Label == b.Label && svc.Domain == b.Domain && svc.PlistPath == b.PlistPath {
			return svc, nil
		}
	}
	return resilienceStackService{}, moduleupdate.ErrDenied
}
func (c resilienceModuleCatalog) Files(ctx context.Context, p moduleupdate.Plan, b moduleupdate.LaunchBinding) (moduleupdate.DeploymentFiles, error) {
	if c.registry == nil {
		return moduleupdate.DeploymentFiles{}, moduleupdate.ErrDenied
	}
	if _, e := c.inPlan(ctx, b); e != nil {
		return moduleupdate.DeploymentFiles{}, e
	}
	target := false
	for _, s := range p.Services {
		if s.ID == b.ServiceID && s.ModuleID == p.Request.ModuleID {
			target = true
		}
	}
	if !target {
		return moduleupdate.DeploymentFiles{}, moduleupdate.ErrDenied
	}
	return c.registry.OpenAdoptedFiles(ctx, p, b)
}

type resilienceModuleLauncher struct {
	catalog  resilienceModuleCatalog
	evidence resilienceModuleExecutionEvidence
}

func (l resilienceModuleLauncher) Validate(ctx context.Context, b moduleupdate.LaunchBinding) error {
	svc, e := l.catalog.inPlan(ctx, b)
	if e != nil {
		return e
	}
	return l.catalog.policy.Operator.ValidateTarget(ctx, svc)
}
func (l resilienceModuleLauncher) Stop(ctx context.Context, b moduleupdate.LaunchBinding) error {
	svc, e := l.catalog.inPlan(ctx, b)
	if e != nil {
		return e
	}
	if e = l.Validate(ctx, b); e != nil {
		return e
	}
	return l.catalog.policy.Operator.Bootout(ctx, svc)
}
func (l resilienceModuleLauncher) Start(ctx context.Context, b moduleupdate.LaunchBinding) error {
	svc, e := l.catalog.inPlan(ctx, b)
	if e != nil {
		return e
	}
	if e = l.Validate(ctx, b); e != nil {
		return e
	}
	if e = l.catalog.policy.Operator.Bootstrap(ctx, svc); e != nil {
		return e
	}
	// Use the existing target's bounded readiness timeout, not a fixed short
	// wait: a healthy cold start can take much longer than launchctl returns.
	return waitResilienceStackReadiness(ctx, svc, l.catalog.policy.Operator)
}
func (l resilienceModuleLauncher) read(ctx context.Context, b moduleupdate.LaunchBinding) (moduleupdate.Witness, resilienceStackSnapshot, error) {
	zero := moduleupdate.Witness{}
	empty := resilienceStackSnapshot{}
	svc, e := l.catalog.inPlan(ctx, b)
	if e != nil || l.evidence == nil {
		return zero, empty, moduleupdate.ErrDenied
	}
	if e = l.Validate(ctx, b); e != nil {
		return zero, empty, e
	}
	op := l.catalog.policy.Operator
	before, e := op.Inspect(ctx, svc)
	if e != nil {
		return zero, empty, e
	}
	w, e := l.evidence.ObserveExecution(ctx, b, before)
	if e != nil {
		return zero, empty, e
	}
	w.Healthy = false
	if before.Running {
		w.Healthy = op.Readiness(ctx, svc) == nil
	}
	after, e := op.Inspect(ctx, svc)
	if e != nil || before != after || !w.Known || w.PID != after.PID || w.Running != after.Running || (w.Running && w.Epoch == "") {
		return zero, empty, moduleupdate.ErrDeploymentUnproven
	}
	// Recheck actual image/epoch across readiness and launchd observation.
	check, e := l.evidence.ObserveExecution(ctx, b, after)
	check.Healthy = w.Healthy
	if e != nil || check != w {
		return zero, empty, moduleupdate.ErrDeploymentUnproven
	}
	return w, after, nil
}
func (l resilienceModuleLauncher) Observe(ctx context.Context, b moduleupdate.LaunchBinding) (moduleupdate.Witness, error) {
	w, _, e := l.read(ctx, b)
	return w, e
}
func (l resilienceModuleLauncher) ReadPlannedExecution(ctx context.Context, svc resilienceStackService, _ bool) (resiliencePlannedWitness, error) {
	zero := resiliencePlannedWitness{}
	for id, mapped := range l.catalog.policy.Bindings {
		if mapped.Label == svc.Label && mapped.Domain == svc.Domain {
			b, e := l.catalog.Service(ctx, l.catalog.policy.Manifest.Services[id])
			if e != nil || b.PlistPath != svc.PlistPath {
				return zero, moduleupdate.ErrDenied
			}
			w, snap, e := l.read(ctx, b)
			if e != nil {
				return zero, e
			}
			return resiliencePlannedWitness{Process: resiliencePlannedProcess{PID: w.PID, ProcessIdentity: w.Epoch, Loaded: snap.Loaded, Running: snap.Running, Disabled: snap.Disabled, IntentionallyStopped: l.catalog.policy.Manifest.Services[id].IntentionallyStopped}, Version: w.Identity.Version, ArtifactSHA256: w.Identity.Digest, ExecutionIdentity: w.Identity.ExecutableID}, nil
		}
	}
	return zero, moduleupdate.ErrDenied
}

type resilienceModuleGuard struct {
	store *resilienceModuleJournalStore
	drain resilienceModuleDrainEvidence
}

func (g resilienceModuleGuard) VerifyObservation(ctx context.Context, m moduleupdate.Manifest) error {
	if ctx.Err() != nil || !reflect.DeepEqual(m, g.store.Manifest) {
		return moduleupdate.ErrDenied
	}
	_, _, _, e := g.store.boundPolicy()
	return e
}
func (g resilienceModuleGuard) VerifyPending(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) error {
	return g.verifyPending(ctx, p, s, false)
}
func (g resilienceModuleGuard) VerifyRecoveryPending(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) error {
	return g.verifyPending(ctx, p, s, true)
}
func (g resilienceModuleGuard) verifyPending(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step, resolving bool) error {
	if e := g.VerifyObservation(ctx, g.store.Manifest); e != nil {
		return e
	}
	_, mh, ph, e := g.store.boundPolicy()
	if e != nil || mh != p.ManifestSHA256 {
		return moduleupdate.ErrDenied
	}
	state, e := g.store.Repository.Load()
	if e != nil || validateResilienceStackStateFields(state) != nil || state.PlannedUpdate == nil || state.ModuleUpdateJournal == nil || state.ModuleUpdateJournal.Active == nil {
		return moduleupdate.ErrDenied
	}
	rec := state.ModuleUpdateJournal.Active
	u := state.PlannedUpdate
	hash, e := jsonSHA256(p)
	if e != nil || hash != rec.PlanSHA256 || !reflect.DeepEqual(p, rec.Plan) || rec.Pending == nil || *rec.Pending != s || u.PolicySHA256 != ph {
		return moduleupdate.ErrDenied
	}
	deadline := rec.Plan.Deadline
	// During recovery, a pending forward effect is *only observed* by
	// ProveTerminal. It may have expired and must not be performed again.
	if !rec.RecoveryDeadline.IsZero() {
		deadline = rec.RecoveryDeadline
	}
	if !g.store.Now().Before(deadline) {
		return moduleupdate.ErrRecovery
	}
	if resolving {
		if rec.RecoveryDeadline.IsZero() {
			return moduleupdate.ErrDenied
		}
	} else if (s.Rollback && rec.Phase != moduleupdate.RollingBack) || (!s.Rollback && (u.AbortRequired || rec.Phase != moduleupdate.Applying)) {
		return moduleupdate.ErrRecovery
	}
	return nil
}
func (g resilienceModuleGuard) Drain(ctx context.Context, p moduleupdate.Plan, b moduleupdate.LaunchBinding) error {
	if g.drain == nil {
		return moduleupdate.ErrDenied
	}
	return g.drain.DrainExactTarget(ctx, p, b)
}
func (g resilienceModuleGuard) CommitBaseline(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) error {
	if g.drain == nil || (s.Action != moduleupdate.CommitNew && s.Action != moduleupdate.CommitOld) {
		return moduleupdate.ErrDenied
	}
	// Validate owner-side ingress/checkpoint state. Controller's subsequent
	// compare/swap is the sole terminal monitor/baseline commit.
	return g.drain.VerifyFinalIngress(ctx, p, s)
}
func (g resilienceModuleGuard) ProveTerminal(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) (moduleupdate.Outcome, error) {
	if g.drain == nil {
		return moduleupdate.Unknown, moduleupdate.ErrDenied
	}
	return g.drain.ProveExactTerminal(ctx, p, s)
}

var _ moduleupdate.DeploymentCatalog = resilienceModuleCatalog{}
var _ moduleupdate.DeploymentLauncher = resilienceModuleLauncher{}
var _ moduleupdate.DeploymentGuard = resilienceModuleGuard{}
var _ resiliencePlannedWitnessReader = resilienceModuleLauncher{}
var _ resilienceModuleExecutorFactory = resilienceModuleDeploymentFactory{}

func (f resilienceModuleDeploymentFactory) ReleaseAfterCommit(ctx context.Context, rec moduleupdate.Record) error {
	releaser, ok := f.drain.(resilienceModulePostCommitRelease)
	if !ok {
		return moduleupdate.ErrDenied
	}
	return releaser.ReleaseAfterCommit(ctx, rec)
}

func validateRequiredModuleRuntimeContinuity(m moduleupdate.Manifest, bindings map[string]resilienceModuleBinding, continuity map[string]bool) error {
	for id, b := range bindings {
		switch b.Label {
		case "com.rencrow.mio-gemma4", "com.rencrow.qwen36-wild", "com.rencrow.llm-runtime-205", "com.rencrow.llm-runtime-206":
			svc, ok := m.Services[id]
			if !ok || !m.Modules[svc.ModuleID].ProtectedOnly || !continuity[id] {
				return moduleupdate.ErrDenied
			}
		}
	}
	return nil
}
