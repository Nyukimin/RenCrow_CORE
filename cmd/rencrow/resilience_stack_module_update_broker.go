package main

// The module broker reuses the existing protected launchd-plan/state/lock.
// The request cannot provide any path, command, service label, UID, credential
// or privilege. A separately installed, authenticated owner transport must
// supply the request verifier and the independently witnessed deployment
// adapter. This file adds no automatic listener, CLI privilege grant or job.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"regexp"
	"strings"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

const (
	resilienceModuleBrokerSchema    = "rencrow.module-update-policy/v1"
	resilienceModulePolicyPath      = "/Library/Application Support/RenCrow/module-update-policy.v1.json"
	resilienceModulePolicyMaxBytes  = 1 << 20
	resilienceModuleRequestMaxBytes = 2048
)

var resilienceModuleCanonicalID = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,127}$`)

type resilienceModuleBrokerRequest struct {
	Action      string `json:"action"`
	OperationID string `json:"operation_id"`
	ModuleID    string `json:"module_id"`
	ReleaseID   string `json:"release_id"`
}

func (r resilienceModuleBrokerRequest) valid() bool {
	return (r.Action == "begin" || r.Action == "recover") && resilienceModuleCanonicalID.MatchString(r.OperationID) && resilienceModuleCanonicalID.MatchString(r.ModuleID) && resilienceModuleCanonicalID.MatchString(r.ReleaseID)
}
func (r resilienceModuleBrokerRequest) operation() moduleupdate.Request {
	return moduleupdate.Request{OperationID: r.OperationID, ModuleID: r.ModuleID, ReleaseID: r.ReleaseID}
}
func decodeResilienceModuleBrokerRequest(r io.Reader) (resilienceModuleBrokerRequest, error) {
	var out resilienceModuleBrokerRequest
	b, e := io.ReadAll(io.LimitReader(r, resilienceModuleRequestMaxBytes+1))
	if e != nil || len(b) == 0 || len(b) > resilienceModuleRequestMaxBytes {
		return out, moduleupdate.ErrInvalid
	}
	// Reject repeated keys rather than letting JSON silently replace earlier
	// authenticated properties. Only four exact string fields are accepted.
	values, e := decodeModulePolicyObject(b)
	if e != nil || len(values) != 4 {
		return out, moduleupdate.ErrInvalid
	}
	for k, dst := range map[string]*string{"action": &out.Action, "operation_id": &out.OperationID, "module_id": &out.ModuleID, "release_id": &out.ReleaseID} {
		v, ok := values[k]
		if !ok || json.Unmarshal(v, dst) != nil || *dst == "" {
			return resilienceModuleBrokerRequest{}, moduleupdate.ErrInvalid
		}
	}
	if !out.valid() {
		return resilienceModuleBrokerRequest{}, moduleupdate.ErrInvalid
	}
	return out, nil
}
func decodeModulePolicyObject(b []byte) (map[string]json.RawMessage, error) {
	// A bounded raw parser rejects duplicate keys at the request envelope.
	// Policy uses a separate strict typed decoder and root-protected file.
	d := json.NewDecoder(bytes.NewReader(b))
	tok, e := d.Token()
	if e != nil || tok != json.Delim('{') {
		return nil, moduleupdate.ErrInvalid
	}
	m := map[string]json.RawMessage{}
	for d.More() {
		keyTok, e := d.Token()
		k, ok := keyTok.(string)
		if e != nil || !ok {
			return nil, moduleupdate.ErrInvalid
		}
		if _, exists := m[k]; exists {
			return nil, moduleupdate.ErrInvalid
		}
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return nil, moduleupdate.ErrInvalid
		}
		m[k] = raw
	}
	if tok, e = d.Token(); e != nil || tok != json.Delim('}') {
		return nil, moduleupdate.ErrInvalid
	}
	var extra any
	if e = d.Decode(&extra); !errors.Is(e, io.EOF) {
		return nil, moduleupdate.ErrInvalid
	}
	return m, nil
}

type resilienceModuleBrokerPolicy struct {
	Schema                    string                             `json:"schema"`
	LaunchPlanSHA256          string                             `json:"launch_plan_sha256"`
	Manifest                  moduleupdate.Manifest              `json:"manifest"`
	Bindings                  map[string]resilienceModuleBinding `json:"bindings"`
	BudgetSeconds             int                                `json:"budget_seconds"`
	ArtifactCatalogSHA256     string                             `json:"artifact_catalog_sha256,omitempty"`
	RuntimeContinuityServices []string                           `json:"runtime_continuity_services,omitempty"`
	Owner                     *resilienceModuleEnrolledOwner     `json:"owner,omitempty"`
}

func readResilienceModuleBrokerPolicy() (resilienceModuleBrokerPolicy, error) {
	p, e := readResilienceModuleBrokerPolicyAt(resilienceModulePolicyPath, 0)
	if e != nil || p.Owner == nil || p.Owner.Mode == "adhoc-exact-fixture" {
		return resilienceModuleBrokerPolicy{}, moduleupdate.ErrDenied
	}
	return p, nil
}
func readResilienceModuleBrokerPolicyAt(path string, owner int) (resilienceModuleBrokerPolicy, error) {
	var p resilienceModuleBrokerPolicy
	if e := validateResilienceStackProtectedFile(path, owner, false); e != nil {
		return p, e
	}
	f, e := os.Open(path)
	if e != nil {
		return p, e
	}
	defer f.Close()
	if owner == 0 {
		if e = verifyModuleRootPolicyDescriptor(path, f); e != nil {
			return p, e
		}
	}
	// All ancestors are protected by the existing plan-file validator; read
	// back the opened descriptor as well, not merely a pathname stat.
	st, e := f.Stat()
	if e != nil {
		return p, e
	}
	onPath, pe := os.Lstat(path)
	if pe != nil || onPath.Mode()&os.ModeSymlink != 0 || !os.SameFile(st, onPath) {
		return p, moduleupdate.ErrDenied
	}
	uid, e := resilienceStackFileOwner(st)
	if e != nil || uid != owner || !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 || st.Size() > resilienceModulePolicyMaxBytes {
		return p, moduleupdate.ErrDenied
	}
	b, e := io.ReadAll(io.LimitReader(f, resilienceModulePolicyMaxBytes+1))
	if e != nil || len(b) > resilienceModulePolicyMaxBytes {
		return p, moduleupdate.ErrDenied
	}
	if !uniqueModulePolicyJSON(b) {
		return p, moduleupdate.ErrDenied
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if e = d.Decode(&p); e != nil {
		return resilienceModuleBrokerPolicy{}, moduleupdate.ErrInvalid
	}
	var extra any
	if e = d.Decode(&extra); !errors.Is(e, io.EOF) {
		return resilienceModuleBrokerPolicy{}, moduleupdate.ErrInvalid
	}
	if p.Schema != resilienceModuleBrokerSchema || !resilienceStackStateHashPattern.MatchString(p.LaunchPlanSHA256) || p.BudgetSeconds <= 0 || p.BudgetSeconds > 600 {
		return resilienceModuleBrokerPolicy{}, moduleupdate.ErrDenied
	}
	return p, nil
}

// No authentication decision is inferred from a caller-reported UID or
// payload. The actual transport must independently establish code/peer and
// owner authorization for the exact canonical request, including action.
// Every request (including recovery/duplicate) is authenticated before any
// protected state read or lock acquisition.
type resilienceModuleRequestVerifier interface {
	VerifyModuleRequest(context.Context, resilienceModuleBrokerRequest) error
}
type resilienceModuleExecutorFactory interface {
	PrepareModuleExecutor(context.Context, resilienceModuleBrokerPolicy, *resilienceModuleJournalStore, moduleupdate.Request) (moduleupdate.Executor, error)
}

type resilienceModuleBroker struct {
	uid         func() int
	lock        func() (func(), error)
	maintenance func() (bool, error)
	loadPlan    func() (resilienceStackPlan, error)
	loadPolicy  func() (resilienceModuleBrokerPolicy, error)
	repository  resilienceModuleStateRepository
	operator    resilienceStackOperator
	witness     resiliencePlannedWitnessReader
	verifier    resilienceModuleRequestVerifier
	factory     resilienceModuleExecutorFactory
	now         func() time.Time
}

// The only real-host constructor is fixed to the existing root-protected
// monitor entry points. It cannot accept lock, path, UID or launch commands.
// No code invokes this until an independently authenticated owner transport
// and the reviewed deployment executor have been installed.
func newResilienceModuleBroker(verifier resilienceModuleRequestVerifier, factory resilienceModuleExecutorFactory, witness resiliencePlannedWitnessReader) resilienceModuleBroker {
	return resilienceModuleBroker{uid: os.Geteuid, lock: acquireResilienceStackLock, maintenance: resilienceStackMaintenanceActive,
		loadPlan: readResilienceStackPlan, loadPolicy: readResilienceModuleBrokerPolicy,
		repository: resilienceStackFileStateStore{}, operator: newResilienceStackOperator(), witness: witness, verifier: verifier, factory: factory, now: time.Now}
}

type heldResilienceModuleAuthority struct {
	authenticated bool
	alreadyHeld   bool
	manifest      moduleupdate.Manifest
	used          bool
}

func (a *heldResilienceModuleAuthority) Authorize(ctx context.Context) error {
	if ctx.Err() != nil || !a.authenticated || !a.alreadyHeld {
		return moduleupdate.ErrDenied
	}
	return nil
}
func (a *heldResilienceModuleAuthority) TryLock(ctx context.Context) (func(), error) {
	if e := a.Authorize(ctx); e != nil || a.used {
		return nil, moduleupdate.ErrDenied
	}
	a.used = true
	// The outer broker acquired the actual shared root monitor lock before
	// reading policy or preparing an executor. Only that outer scope owns
	// release; this adapter does not bypass or create a second lock.
	return func() {}, nil
}
func (a *heldResilienceModuleAuthority) TrustedManifest(ctx context.Context) (moduleupdate.Manifest, error) {
	if e := a.Authorize(ctx); e != nil || !a.used {
		return moduleupdate.Manifest{}, moduleupdate.ErrDenied
	}
	return a.manifest, nil
}
func (b resilienceModuleBroker) Handle(ctx context.Context, r resilienceModuleBrokerRequest) (moduleupdate.Record, error) {
	zero := moduleupdate.Record{}
	if ctx == nil || ctx.Err() != nil || b.uid == nil || b.uid() != 0 || b.lock == nil || b.maintenance == nil || b.loadPlan == nil || b.loadPolicy == nil || b.repository == nil || b.operator == nil || b.verifier == nil || b.factory == nil || b.now == nil || !r.valid() {
		return zero, moduleupdate.ErrDenied
	}
	if b.verifier.VerifyModuleRequest(ctx, r) != nil {
		return zero, moduleupdate.ErrDenied
	}
	release, e := b.lock()
	if e != nil {
		return zero, moduleupdate.ErrBusy
	}
	if release == nil {
		return zero, moduleupdate.ErrDenied
	}
	defer release()
	// Re-prove the exact peer and protected owner intent inside the shared lock.
	if b.verifier.VerifyModuleRequest(ctx, r) != nil {
		return zero, moduleupdate.ErrDenied
	}
	if hold, e := b.maintenance(); e != nil || hold {
		return zero, moduleupdate.ErrBusy
	}
	plan, e := b.loadPlan()
	if e != nil {
		return zero, e
	}
	policy, e := b.loadPolicy()
	if e != nil {
		return zero, e
	}
	hash, e := resilienceStackPlanSHA256(plan)
	if e != nil || hash != policy.LaunchPlanSHA256 || policy.Schema != resilienceModuleBrokerSchema || policy.BudgetSeconds <= 0 || policy.BudgetSeconds > 600 {
		return zero, moduleupdate.ErrDenied
	}
	mod, ok := policy.Manifest.Modules[r.ModuleID]
	if !ok {
		return zero, moduleupdate.ErrDenied
	}
	if _, ok = mod.Releases[r.ReleaseID]; !ok {
		return zero, moduleupdate.ErrDenied
	}
	store := resilienceModuleJournalStore{UID: 0, Plan: plan, Manifest: policy.Manifest, Bindings: policy.Bindings, Repository: b.repository, Operator: b.operator, Witness: b.witness, Now: b.now}
	exec, e := b.factory.PrepareModuleExecutor(ctx, policy, &store, r.operation())
	if e != nil || exec == nil || store.Witness == nil {
		return zero, moduleupdate.ErrDenied
	}
	if _, _, _, e = store.boundPolicy(); e != nil {
		return zero, e
	}
	// Re-read the exact policy and plan after adapter preparation. A changed
	// root policy is not resolved by adopting a newer unreviewed release.
	again, pe := b.loadPolicy()
	againPlan, le := b.loadPlan()
	if pe != nil || le != nil || !reflect.DeepEqual(policy, again) || !reflect.DeepEqual(plan, againPlan) {
		return zero, moduleupdate.ErrConflict
	}
	auth := &heldResilienceModuleAuthority{authenticated: true, alreadyHeld: true, manifest: policy.Manifest}
	defer func() { auth.alreadyHeld = false }()
	ctl := moduleupdate.Controller{Authority: auth, Store: store, Executor: exec, Budget: time.Duration(policy.BudgetSeconds) * time.Second}
	var result moduleupdate.Record
	if r.Action == "begin" {
		result, e = ctl.Begin(ctx, r.operation())
	} else {
		result, e = ctl.Recover(ctx, r.operation())
	}
	if e != nil {
		return result, e
	}
	// A real deployment factory keeps the owner ingress seal until the
	// durable terminal receipt/monitor baseline have been committed. On a
	// duplicate or recovery call, the same terminal receipt safely retries
	// only the idempotent release, never the binary/process mutations.
	if fin, ok := b.factory.(resilienceModulePostCommitRelease); ok {
		if e = fin.ReleaseAfterCommit(ctx, result); e != nil {
			return result, moduleupdate.ErrRecovery
		}
	}
	return result, nil
}

// OwnerInvocationExecutor adapter for the independent challenge/peer broker.
// Only the consumed exact invocation is admitted. Both request proof and the
// protected root policy digest are rechecked inside the shared monitor lock.
func (b resilienceModuleBroker) ExecuteOwnerInvocation(ctx context.Context, i moduleupdate.OwnerInvocation, binding moduleupdate.OwnerPolicyBinding, recheck func(context.Context) error) (moduleupdate.Phase, error) {
	if recheck == nil || b.loadPolicy == nil {
		return "", moduleupdate.ErrDenied
	}
	r := resilienceModuleBrokerRequest{Action: string(i.Operation), OperationID: i.Request.OperationID, ModuleID: i.Request.ModuleID, ReleaseID: i.Request.ReleaseID}
	base := b.loadPolicy
	b.loadPolicy = func() (resilienceModuleBrokerPolicy, error) {
		p, e := base()
		if e != nil {
			return p, e
		}
		bound, e := moduleOwnerPolicyBinding(p)
		if e != nil || bound != binding {
			return resilienceModuleBrokerPolicy{}, moduleupdate.ErrDenied
		}
		return p, nil
	}
	b.verifier = boundModuleRequestVerifier{exact: r, recheck: recheck}
	rec, e := b.Handle(ctx, r)
	return rec.Phase, e
}

type boundModuleRequestVerifier struct {
	exact   resilienceModuleBrokerRequest
	recheck func(context.Context) error
}

func (v boundModuleRequestVerifier) VerifyModuleRequest(ctx context.Context, r resilienceModuleBrokerRequest) error {
	if r != v.exact || v.recheck == nil {
		return moduleupdate.ErrDenied
	}
	return v.recheck(ctx)
}
func moduleOwnerPolicyBinding(p resilienceModuleBrokerPolicy) (moduleupdate.OwnerPolicyBinding, error) {
	ph, e := jsonSHA256(p)
	if e != nil {
		return moduleupdate.OwnerPolicyBinding{}, e
	}
	mh, e := jsonSHA256(p.Manifest)
	if e != nil {
		return moduleupdate.OwnerPolicyBinding{}, e
	}
	return moduleupdate.OwnerPolicyBinding{Revision: "policy-" + ph, ManifestSHA256: mh}, nil
}

var _ moduleupdate.OwnerInvocationExecutor = resilienceModuleBroker{}

func uniqueModulePolicyJSON(b []byte) bool {
	d := json.NewDecoder(bytes.NewReader(b))
	var walk func(int) bool
	walk = func(depth int) bool {
		if depth > 64 {
			return false
		}
		v, e := d.Token()
		if e != nil {
			return false
		}
		switch v {
		case json.Delim('{'):
			seen := map[string]bool{}
			for d.More() {
				tok, e := d.Token()
				k, ok := tok.(string)
				if e != nil || !ok || seen[strings.ToLower(k)] {
					return false
				}
				seen[strings.ToLower(k)] = true
				if !walk(depth + 1) {
					return false
				}
			}
			end, e := d.Token()
			return e == nil && end == json.Delim('}')
		case json.Delim('['):
			for d.More() {
				if !walk(depth + 1) {
					return false
				}
			}
			end, e := d.Token()
			return e == nil && end == json.Delim(']')
		case json.Delim('}'), json.Delim(']'):
			return false
		default:
			return true
		}
	}
	if !walk(0) {
		return false
	}
	_, e := d.Token()
	return errors.Is(e, io.EOF)
}
