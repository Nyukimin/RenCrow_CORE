//go:build darwin && cgo

package main

/*
#include <xpc/xpc.h>
#include <unistd.h>
static xpc_connection_t create_fixed_owner_fixture_listener(void){
    if(geteuid()!=0)return NULL;
    return xpc_connection_create_mach_service("com.rencrow.owner-module-update.fixture",NULL,XPC_CONNECTION_MACH_SERVICE_LISTENER);
}
*/
import "C"

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate/ownerxpc"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"reflect"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// Fixture-only root journal and lock; NEVER use the production resilience
// stack state or hold. The only allowed target is the benign fixed job.
type ownerFixtureJournal struct{}

func (ownerFixtureJournal) Load(ctx context.Context) (moduleupdate.Journal, error) {
	zero := moduleupdate.Journal{}
	if ctx.Err() != nil || os.Geteuid() != 0 {
		return zero, moduleupdate.ErrDenied
	}
	p := filepath.Join(ownerFixtureDir, "journal.json")
	f, e := openModuleRootProtectedFile(p, false)
	if e != nil {
		return zero, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if e != nil || len(raw) > 1<<20 || !uniqueModulePolicyJSON(raw) {
		return zero, moduleupdate.ErrDenied
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if e = d.Decode(&zero); e != nil {
		return moduleupdate.Journal{}, e
	}
	var extra any
	if e = d.Decode(&extra); !errors.Is(e, io.EOF) {
		return moduleupdate.Journal{}, moduleupdate.ErrDenied
	}
	return zero, nil
}
func (s ownerFixtureJournal) CompareSwap(ctx context.Context, expected uint64, next moduleupdate.Journal) error {
	old, e := s.Load(ctx)
	if e != nil || old.Revision != expected || expected == ^uint64(0) || next.Revision != expected+1 || !oldReceiptsPreserved(old.Completed, next.Completed) {
		return moduleupdate.ErrConflict
	}
	// Exact immutable fixture directory ownership/ACL was revalidated by Load.
	raw, e := json.Marshal(next)
	if e != nil || len(raw) > 1<<20 {
		return moduleupdate.ErrDenied
	}
	f, e := os.CreateTemp(ownerFixtureDir, ".journal-")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	defer f.Close()
	if e = f.Chmod(0o600); e != nil {
		return e
	}
	if _, e = f.Write(raw); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(name, filepath.Join(ownerFixtureDir, "journal.json")); e != nil {
		return e
	}
	dir, e := os.Open(ownerFixtureDir)
	if e != nil {
		return e
	}
	defer dir.Close()
	return dir.Sync()
}

type ownerFixtureAuthority struct{ policy ownerFixturePolicy }

func (a ownerFixtureAuthority) Authorize(ctx context.Context) error {
	if ctx.Err() != nil || os.Geteuid() != 0 {
		return moduleupdate.ErrDenied
	}
	p, e := readOwnerFixturePolicy()
	if e != nil || !reflect.DeepEqual(p, a.policy) {
		return moduleupdate.ErrDenied
	}
	return nil
}
func (a ownerFixtureAuthority) TryLock(ctx context.Context) (func(), error) {
	if e := a.Authorize(ctx); e != nil {
		return nil, e
	}
	path := filepath.Join(ownerFixtureDir, "lock")
	checked, e := openModuleRootProtectedFile(path, false)
	if e != nil {
		return nil, e
	}
	defer checked.Close()
	fd, e := unix.Open(path, unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), path)
	i, e := f.Stat()
	j, je := checked.Stat()
	if e != nil || je != nil || !os.SameFile(i, j) || i.Mode().Perm() != 0o600 {
		f.Close()
		return nil, moduleupdate.ErrDenied
	}
	if e = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		f.Close()
		return nil, moduleupdate.ErrBusy
	}
	return func() { unix.Flock(fd, unix.LOCK_UN); f.Close() }, nil
}
func (a ownerFixtureAuthority) TrustedManifest(ctx context.Context) (moduleupdate.Manifest, error) {
	if e := a.Authorize(ctx); e != nil {
		return moduleupdate.Manifest{}, e
	}
	return a.policy.Policy.Manifest, nil
}

// Fixed scope operator. Exact system job and immutable plist only; no dynamic
// command construction, production label, shell, PID supplied by request.
type ownerFixtureLauncher struct {
	op       resilienceStackOperator
	evidence resilienceDarwinModuleExecutionEvidence
}

func fixtureBinding() moduleupdate.LaunchBinding {
	return moduleupdate.LaunchBinding{ServiceID: "fixture-job", LogicalDomain: "system", Label: ownerFixtureJobLabel, Domain: "system", PlistPath: ownerFixtureJobPlist}
}
func fixtureService() resilienceStackService {
	return resilienceStackService{Label: ownerFixtureJobLabel, Domain: "system", PlistPath: ownerFixtureJobPlist, Readiness: resilienceStackReadiness{Kind: "process", TimeoutSeconds: 15}}
}
func (l ownerFixtureLauncher) Validate(ctx context.Context, b moduleupdate.LaunchBinding) error {
	if b != fixtureBinding() || l.op == nil {
		return moduleupdate.ErrDenied
	}
	return l.op.ValidateTarget(ctx, fixtureService())
}
func (l ownerFixtureLauncher) Stop(ctx context.Context, b moduleupdate.LaunchBinding) error {
	if e := l.Validate(ctx, b); e != nil {
		return e
	}
	return l.op.Bootout(ctx, fixtureService())
}
func (l ownerFixtureLauncher) Start(ctx context.Context, b moduleupdate.LaunchBinding) error {
	if e := l.Validate(ctx, b); e != nil {
		return e
	}
	if e := l.op.Bootstrap(ctx, fixtureService()); e != nil {
		return e
	}
	return waitResilienceStackReadiness(ctx, fixtureService(), l.op)
}
func (l ownerFixtureLauncher) Observe(ctx context.Context, b moduleupdate.LaunchBinding) (moduleupdate.Witness, error) {
	zero := moduleupdate.Witness{}
	if e := l.Validate(ctx, b); e != nil {
		return zero, e
	}
	before, e := l.op.Inspect(ctx, fixtureService())
	if e != nil {
		return zero, e
	}
	w, e := l.evidence.ObserveExecution(ctx, b, before)
	if e != nil {
		return zero, e
	}
	w.Healthy = false
	if before.Running {
		w.Healthy = l.op.Readiness(ctx, fixtureService()) == nil
	}
	after, e := l.op.Inspect(ctx, fixtureService())
	if e != nil || before != after {
		return zero, moduleupdate.ErrDeploymentUnproven
	}
	return w, nil
}

type ownerFixtureGuard struct {
	store    ownerFixtureJournal
	manifest moduleupdate.Manifest
	launcher ownerFixtureLauncher
}

func (g ownerFixtureGuard) VerifyObservation(ctx context.Context, m moduleupdate.Manifest) error {
	if ctx.Err() != nil || !reflect.DeepEqual(m, g.manifest) {
		return moduleupdate.ErrDenied
	}
	return nil
}
func (g ownerFixtureGuard) pending(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step, recovery bool) error {
	j, e := g.store.Load(ctx)
	if e != nil || j.Active == nil || j.Active.Pending == nil || *j.Active.Pending != s || !reflect.DeepEqual(j.Active.Plan, p) || j.Active.PlanSHA256 != ownerPlanDigest(p) {
		return moduleupdate.ErrDenied
	}
	if recovery {
		if j.Active.RecoveryDeadline.IsZero() {
			return moduleupdate.ErrDenied
		}
	} else if (s.Rollback && j.Active.Phase != moduleupdate.RollingBack) || (!s.Rollback && j.Active.Phase != moduleupdate.Applying) {
		return moduleupdate.ErrDenied
	}
	return nil
}
func (g ownerFixtureGuard) VerifyPending(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) error {
	return g.pending(ctx, p, s, false)
}
func (g ownerFixtureGuard) VerifyRecoveryPending(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) error {
	return g.pending(ctx, p, s, true)
}
func (g ownerFixtureGuard) Drain(ctx context.Context, p moduleupdate.Plan, b moduleupdate.LaunchBinding) error {
	// Exact benign fixture executable has no inputs/ports/tools/other owners.
	// This fixture authority MUST NOT be used for any production module.
	if b != fixtureBinding() || p.Request.ModuleID != "fixture" {
		return moduleupdate.ErrDenied
	}
	return g.launcher.Validate(ctx, b)
}
func (g ownerFixtureGuard) CommitBaseline(context.Context, moduleupdate.Plan, moduleupdate.Step) error {
	return nil
}
func (g ownerFixtureGuard) ProveTerminal(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) (moduleupdate.Outcome, error) {
	// A crash during a real launchctl call is not inferred from transient
	// absence. This first root fixture only replays known durable terminal
	// receipts. Unknown pending effects remain fail-closed until explicit
	// verified cleanup/recovery; a reverse approved update tests restoration.
	if e := g.pending(ctx, p, s, true); e != nil {
		return moduleupdate.Unknown, e
	}
	return moduleupdate.Unknown, moduleupdate.ErrDeploymentUnproven
}

type ownerFixtureEnrollment struct{ initial ownerFixturePolicy }

func (v ownerFixtureEnrollment) VerifyInstalledOwnerEnrollment(ctx context.Context) (ownerxpc.Enrollment, error) {
	zero := ownerxpc.Enrollment{}
	p, e := readOwnerFixturePolicy()
	if e != nil || !reflect.DeepEqual(p, v.initial) {
		return zero, moduleupdate.ErrDenied
	}
	path := filepath.Join(ownerFixtureDir, "client")
	f, e := openModuleRootProtectedFile(path, true)
	if e != nil {
		return zero, e
	}
	defer f.Close()
	if p.Policy.Owner.Mode == "adhoc-exact-fixture" {
		e = verifyFixtureAdHocStaticCode(path, p.Policy.Owner.Identifier, p.Policy.Owner.CDHash, p.Policy.Owner.ArtifactSHA256)
	} else {
		e = verifyModuleOwnerStaticSignature(path, p.Policy.Owner)
	}
	if e != nil {
		return zero, e
	}
	before, e := f.Stat()
	after, ae := os.Lstat(path)
	if e != nil || ae != nil || !os.SameFile(before, after) {
		return zero, moduleupdate.ErrDenied
	}
	hash, e := jsonSHA256(p.Policy.Owner)
	if e != nil {
		return zero, e
	}
	o := p.Policy.Owner
	return ownerxpc.Enrollment{UID: o.UID, Identifier: o.Identifier, TeamID: o.TeamID, CDHash: o.CDHash, Revision: "owner-" + hash, Mode: o.Mode, ArtifactSHA256: o.ArtifactSHA256}, nil
}
func runOwnerFixtureBroker() error {
	if os.Geteuid() != 0 {
		return moduleupdate.ErrDenied
	}
	p, e := readOwnerFixturePolicy()
	if e != nil {
		return e
	}
	// Verify fixed job and broker plist shapes independently of the
	// catalogue and installation script; no arbitrary ProgramArguments.
	if e = verifyOwnerFixturePlists(context.Background(), p); e != nil {
		return e
	}
	self := filepath.Join(ownerFixtureDir, "broker")
	selfFile, e := openModuleRootProtectedFile(self, true)
	if e != nil {
		return e
	}
	defer selfFile.Close()
	st, e := selfFile.Stat()
	if e != nil {
		return e
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return moduleupdate.ErrDenied
	}
	runtimeImage, e := readDarwinModuleLoadedImage(context.Background(), os.Getpid(), self, uint64(sys.Ino), uint32(sys.Dev))
	if e != nil || runtimeImage.UID != 0 {
		return moduleupdate.ErrDenied
	}
	if p.BrokerMode == "adhoc-exact-fixture" {
		e = verifyFixtureAdHocStaticCode(self, p.BrokerIdentifier, p.BrokerCDHash, p.BrokerSHA256)
	} else {
		e = verifyModuleStaticCode(self, p.BrokerIdentifier, p.BrokerTeamID, p.BrokerCDHash)
	}
	if e != nil {
		return e
	}
	// Only an actual instance launched by the exact fixed system daemon with
	// matching PID may register this Mach service. CLI root by itself isn't
	// enough, and no production daemon/name is accepted here.
	brokerSvc := resilienceStackService{Label: ownerFixtureBrokerLabel, Domain: "system", PlistPath: ownerFixtureBrokerPlist, Readiness: resilienceStackReadiness{Kind: "process", TimeoutSeconds: 3}}
	op := newResilienceStackOperator()
	if e = op.ValidateTarget(context.Background(), brokerSvc); e != nil {
		return e
	}
	snap, e := op.Inspect(context.Background(), brokerSvc)
	if e != nil || snap.PID != os.Getpid() || !snap.Running {
		return moduleupdate.ErrDenied
	}
	c, e := moduleupdate.OpenProtectedCatalog(filepath.Join(ownerFixtureDir, "fixture-catalog.json"), p.Policy.Manifest)
	if e != nil || c.PolicyDigest() != p.Policy.ArtifactCatalogSHA256 {
		return moduleupdate.ErrDenied
	}
	fixed := func(name string) moduleupdate.ProtectedFileSpec {
		return moduleupdate.ProtectedFileSpec{Directory: ownerFixtureDir, Name: name, OwnerUID: 0, GID: 0}
	}
	if e = c.VerifyFixedDeploymentPaths("fixture-job", fixed("fixture-live"), map[string]moduleupdate.ProtectedFileSpec{"fixture-v1": fixed("fixture-v1"), "fixture-v2": fixed("fixture-v2")}, filepath.Join(ownerFixtureDir, "backups"), int(p.Policy.Owner.UID)); e != nil {
		return e
	}
	b, e := c.Service(context.Background(), p.Policy.Manifest.Services["fixture-job"])
	if e != nil || b != fixtureBinding() {
		return moduleupdate.ErrDenied
	}
	registry := resilienceProtectedModuleRegistry{catalog: c, manifest: p.Policy.Manifest, continuity: map[string]bool{}}
	evidence := resilienceDarwinModuleExecutionEvidence{catalog: registry, cache: &resilienceImageDigestCache{}}
	launcher := ownerFixtureLauncher{op: op, evidence: evidence}
	store := ownerFixtureJournal{}
	guard := ownerFixtureGuard{store: store, manifest: p.Policy.Manifest, launcher: launcher}
	deploy := &moduleupdate.DeploymentExecutor{Catalog: c, Launcher: launcher, Guard: guard, ArtifactVerifier: moduleupdate.GoBuildStampVerifier{}}
	executor := ownerFixtureExecutor{base: deploy, guard: guard}
	ctl := moduleupdate.Controller{Authority: ownerFixtureAuthority{policy: p}, Store: store, Executor: executor, Budget: time.Duration(p.Policy.BudgetSeconds) * time.Second}
	base := resilienceModuleOwnerPolicy{load: func() (resilienceModuleBrokerPolicy, error) { q, e := readOwnerFixturePolicy(); return q.Policy, e }}
	policy := ownerFixtureInvocationPolicy{owner: base}
	broker, e := moduleupdate.NewOwnerBroker(ctl, policy, resilienceModuleOwnerIntent{policy: base})
	if e != nil {
		return e
	}
	transport, e := ownerxpc.New(context.Background(), broker, ownerFixtureEnrollment{initial: p})
	if e != nil {
		return e
	}
	listener := C.create_fixed_owner_fixture_listener()
	if listener == nil {
		return moduleupdate.ErrDenied
	}
	if e = transport.BindInstalledFixtureListener(unsafe.Pointer(listener)); e != nil {
		return e
	}
	// Expiration is fail-closed. A separately reviewed root installer owns
	// actual fixture cleanup; this service never manipulates its own plist.
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer cancel()
	deadline := time.NewTimer(time.Until(p.ExpiresAt))
	defer deadline.Stop()
	select {
	case <-ctx.Done():
	case <-deadline.C:
	}
	return nil
}
func cmdOwnerFixtureBroker() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "owner fixture broker accepts no arguments")
		os.Exit(1)
	}
	if e := runOwnerFixtureBroker(); e != nil {
		fmt.Fprintln(os.Stderr, "owner fixture broker admission failed")
		os.Exit(1)
	}
}

func verifyOwnerFixturePlists(ctx context.Context, p ownerFixturePolicy) error {
	owner, e := user.LookupId(strconv.FormatUint(uint64(p.Policy.Owner.UID), 10))
	if e != nil || owner.Username == "" || owner.Username == "root" {
		return moduleupdate.ErrDenied
	}
	verify := func(path string, expected map[string]any) error {
		f, e := openModuleRootProtectedFile(path, false)
		if e != nil {
			return e
		}
		defer f.Close()
		out, e := runResilienceStackCommand(ctx, 3*time.Second, "/usr/bin/plutil", "-convert", "json", "-o", "-", path)
		if e != nil || len(out) > 1<<16 || !uniqueModulePolicyJSON(out) {
			return moduleupdate.ErrDenied
		}
		var actual map[string]any
		if e = json.Unmarshal(out, &actual); e != nil || !reflect.DeepEqual(actual, expected) {
			return moduleupdate.ErrDenied
		}
		return nil
	}
	if e = verify(ownerFixtureJobPlist, map[string]any{"Label": ownerFixtureJobLabel, "ProgramArguments": []any{ownerFixtureLivePath}, "UserName": owner.Username, "RunAtLoad": true, "KeepAlive": true}); e != nil {
		return e
	}
	if e = verify(ownerFixtureBrokerPlist, map[string]any{"Label": ownerFixtureBrokerLabel, "ProgramArguments": []any{filepath.Join(ownerFixtureDir, "broker"), "owner-fixture-broker"}, "RunAtLoad": true, "MachServices": map[string]any{ownerFixtureBrokerLabel: true}}); e != nil {
		return e
	}
	// Bind exact reviewed root plist bytes in the same policy challenge, not
	// merely a logical service name.
	h := sha256.New()
	for i, path := range []string{ownerFixtureJobPlist, ownerFixtureBrokerPlist} {
		f, e := openModuleRootProtectedFile(path, false)
		if e != nil {
			return e
		}
		raw, e := io.ReadAll(io.LimitReader(f, 65537))
		f.Close()
		if e != nil || len(raw) > 65536 {
			return moduleupdate.ErrDenied
		}
		if i > 0 {
			h.Write([]byte{0})
		}
		h.Write(raw)
	}
	if hex.EncodeToString(h.Sum(nil)) != p.Policy.LaunchPlanSHA256 {
		return moduleupdate.ErrDenied
	}
	return nil
}

// Exactly one deliberately failed fixture Start operation. This is not a
// general error injection mechanism or an option in the production broker.
// Durable affirmative NotApplied proof is saved BEFORE returning an error,
// and the fixture bootstrap command is never invoked on this path.
type ownerFixtureExecutor struct {
	base  *moduleupdate.DeploymentExecutor
	guard ownerFixtureGuard
}
type ownerFixtureNotApplied struct {
	OperationID, PlanSHA256 string
	Step                    moduleupdate.Step
	Witness                 moduleupdate.Witness
}

func (e ownerFixtureExecutor) Observe(ctx context.Context, m moduleupdate.Manifest) (map[string]moduleupdate.Witness, error) {
	return e.base.Observe(ctx, m)
}
func deliberateFixtureStartFailure(p moduleupdate.Plan, s moduleupdate.Step) bool {
	return p.Request.OperationID == "fixture-failure-acceptance" && p.Request.ModuleID == "fixture" && p.Request.ReleaseID == "fixture-v2" && s.Action == moduleupdate.Start && s.ServiceID == "fixture-job" && !s.Rollback
}
func (e ownerFixtureExecutor) Apply(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) error {
	if !deliberateFixtureStartFailure(p, s) {
		return e.base.Apply(ctx, p, s)
	}
	if err := e.guard.VerifyPending(ctx, p, s); err != nil {
		return err
	}
	w, err := e.guard.launcher.Observe(ctx, fixtureBinding())
	if err != nil || !w.Known || w.Running || w.PID != 0 || w.Identity != p.Artifacts[s.ServiceID].Identity {
		return moduleupdate.ErrDeploymentUnproven
	}
	f, err := os.OpenFile(filepath.Join(ownerFixtureDir, "failure-receipt.json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return moduleupdate.ErrRecovery
	}
	defer f.Close()
	rec := ownerFixtureNotApplied{OperationID: p.Request.OperationID, PlanSHA256: ownerPlanDigest(p), Step: s, Witness: w}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	if _, err = f.Write(raw); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	dir, err := os.Open(ownerFixtureDir)
	if err != nil {
		return err
	}
	err = dir.Sync()
	dir.Close()
	if err != nil {
		return err
	}
	return moduleupdate.ErrRecovery
}
func (e ownerFixtureExecutor) ResolvePending(ctx context.Context, p moduleupdate.Plan, s moduleupdate.Step) (moduleupdate.Outcome, error) {
	if !deliberateFixtureStartFailure(p, s) {
		return e.base.ResolvePending(ctx, p, s)
	}
	if err := e.guard.VerifyRecoveryPending(ctx, p, s); err != nil {
		return moduleupdate.Unknown, err
	}
	f, err := openModuleRootProtectedFile(filepath.Join(ownerFixtureDir, "failure-receipt.json"), false)
	if err != nil {
		return moduleupdate.Unknown, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(raw) > 4096 || !uniqueModulePolicyJSON(raw) {
		return moduleupdate.Unknown, moduleupdate.ErrDeploymentUnproven
	}
	var rec ownerFixtureNotApplied
	if err = json.Unmarshal(raw, &rec); err != nil || rec.OperationID != p.Request.OperationID || rec.PlanSHA256 != ownerPlanDigest(p) || rec.Step != s {
		return moduleupdate.Unknown, moduleupdate.ErrDeploymentUnproven
	}
	w, err := e.guard.launcher.Observe(ctx, fixtureBinding())
	if err != nil || w != rec.Witness || w.Running || w.Identity != p.Artifacts[s.ServiceID].Identity {
		return moduleupdate.Unknown, moduleupdate.ErrDeploymentUnproven
	}
	return moduleupdate.NotApplied, nil
}

var _ moduleupdate.Executor = ownerFixtureExecutor{}
