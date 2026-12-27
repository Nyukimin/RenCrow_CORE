package moduleupdate

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func copyValue[T any](v T) T { b, _ := json.Marshal(v); var n T; _ = json.Unmarshal(b, &n); return n }

type memoryStore struct {
	mu       sync.Mutex
	j        Journal
	rejectAt uint64
}

func (s *memoryStore) Load(context.Context) (Journal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return copyValue(s.j), nil
}
func (s *memoryStore) CompareSwap(_ context.Context, rev uint64, j Journal) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.j.Revision != rev || j.Revision != rev+1 || s.rejectAt == j.Revision {
		return ErrConflict
	}
	s.j = copyValue(j)
	return nil
}

type auth struct {
	m    Manifest
	lock chan struct{}
	deny bool
}

func (a *auth) Authorize(context.Context) error {
	if a.deny {
		return ErrDenied
	}
	return nil
}
func (a *auth) TryLock(context.Context) (func(), error) {
	select {
	case a.lock <- struct{}{}:
		return func() { <-a.lock }, nil
	default:
		return nil, ErrBusy
	}
}
func (a *auth) TrustedManifest(context.Context) (Manifest, error) { return copyValue(a.m), nil }

type fake struct {
	state                                                     map[string]Witness
	trace                                                     []Step
	backups                                                   map[string]Identity
	store                                                     *memoryStore
	nextpid                                                   int
	fail                                                      Step
	failAfter                                                 bool
	resolve                                                   Outcome
	entered, proceed                                          chan struct{}
	unrelatedChange                                           bool
	provider, dependent                                       string
	dependentRecoveryObservations                             int
	dependentPIDChange, dependentMissing, dependentNeverReady bool
	unrelatedHealthDown                                       bool
}

func (f *fake) Observe(context.Context, Manifest) (map[string]Witness, error) {
	if f.dependentRecoveryObservations > 0 {
		f.dependentRecoveryObservations--
		if f.dependentRecoveryObservations == 0 && !f.dependentNeverReady {
			w := f.state[f.dependent]
			w.Healthy = true
			f.state[f.dependent] = w
		}
	}
	return copyValue(f.state), nil
}
func (f *fake) Apply(ctx context.Context, p Plan, s Step) error {
	j, _ := f.store.Load(ctx)
	if j.Active == nil || j.Active.Pending == nil || *j.Active.Pending != s || j.Active.PlanSHA256 == "" {
		return errors.New("effect without durable intent")
	}
	if f.entered != nil {
		close(f.entered)
		<-f.proceed
		f.entered = nil
	}
	f.trace = append(f.trace, s)
	if s == f.fail && !f.failAfter {
		return errors.New("before")
	}
	w := f.state[s.ServiceID]
	switch s.Action {
	case Backup:
		f.backups[s.ServiceID] = w.Identity
	case Stop:
		w.Running = false
		w.Healthy = false
		w.PID = 0
		w.Epoch = ""
		f.state[s.ServiceID] = w
	case Install:
		w.Identity = p.Artifacts[s.ServiceID].Identity
		f.state[s.ServiceID] = w
	case Restore:
		if f.backups[s.ServiceID] != p.Baseline[s.ServiceID].Identity {
			return errors.New("unverified backup")
		}
		w.Identity = f.backups[s.ServiceID]
		f.state[s.ServiceID] = w
	case Start:
		f.nextpid++
		w.Running = true
		w.Healthy = true
		w.PID = f.nextpid
		w.Epoch = "new-epoch"
		f.state[s.ServiceID] = w
	case CommitNew, CommitOld:
	default:
		return ErrInvalid
	}
	if s.ServiceID == f.provider && f.dependent != "" {
		w := f.state[f.dependent]
		switch s.Action {
		case Stop:
			w.Healthy = false
			if f.dependentPIDChange {
				w.PID++
			}
			if f.dependentMissing {
				delete(f.state, f.dependent)
			} else {
				f.state[f.dependent] = w
			}
		case Start:
			f.dependentRecoveryObservations = 4
		}
	}
	if f.unrelatedHealthDown {
		w := f.state["base"]
		w.Healthy = false
		f.state["base"] = w
	}
	if f.unrelatedChange {
		w := f.state["external"]
		w.PID++
		f.state["external"] = w
	}
	if s == f.fail {
		return errors.New("after")
	}
	return nil
}
func (f *fake) ResolvePending(context.Context, Plan, Step) (Outcome, error) { return f.resolve, nil }

func ident(v string, ch string) Identity {
	return Identity{Version: v, Digest: strings.Repeat(ch, 64), ExecutableID: "binary"}
}
func setup() (Controller, *auth, *memoryStore, *fake, Request) {
	old, new := ident("old", "a"), ident("new", "b")
	svc := map[string]Service{"base": {ID: "base", Domain: "user", ModuleID: "external"}, "alpha": {ID: "alpha", Domain: "system", ModuleID: "target", DependsOn: []string{"base"}}, "beta": {ID: "beta", Domain: "user", ModuleID: "target", DependsOn: []string{"alpha"}}, "external": {ID: "external", Domain: "system", ModuleID: "external", DependsOn: []string{"base"}}}
	mods := map[string]Module{}
	for id, ids := range map[string][]string{"target": {"alpha", "beta"}, "external": {"base", "external"}} {
		art := map[string]Artifact{}
		for _, sid := range ids {
			art[sid] = Artifact{ServiceID: sid, Identity: new}
		}
		mods[id] = Module{ID: id, Services: ids, Releases: map[string]Release{"release": {ID: "release", Artifacts: art}}}
	}
	a := &auth{m: Manifest{Domain: "verified", Modules: mods, Services: svc}, lock: make(chan struct{}, 1)}
	store := &memoryStore{}
	f := &fake{state: map[string]Witness{}, backups: map[string]Identity{}, store: store, nextpid: 100, resolve: Unknown}
	for i, id := range []string{"base", "alpha", "beta", "external"} {
		f.state[id] = Witness{Known: true, Running: true, Healthy: true, PID: i + 1, Epoch: "old-epoch", Identity: old}
	}
	return Controller{Authority: a, Store: store, Executor: f, Budget: time.Minute}, a, store, f, Request{OperationID: "op", ModuleID: "target", ReleaseID: "release"}
}
func TestUpdateMultiModuleAndDuplicate(t *testing.T) {
	c, _, s, f, r := setup()
	before := copyValue(f.state)
	rec, err := c.Begin(context.Background(), r)
	if err != nil || rec.Phase != Committed {
		t.Fatal(rec.Phase, err)
	}
	want := []Step{{Action: Backup, ServiceID: "alpha"}, {Action: Backup, ServiceID: "beta"}, {Action: Stop, ServiceID: "beta"}, {Action: Stop, ServiceID: "alpha"}, {Action: Install, ServiceID: "alpha"}, {Action: Install, ServiceID: "beta"}, {Action: Start, ServiceID: "alpha"}, {Action: Start, ServiceID: "beta"}, {Action: CommitNew}}
	if !reflect.DeepEqual(f.trace, want) {
		t.Fatal(f.trace)
	}
	for _, id := range []string{"base", "external"} {
		if f.state[id] != before[id] {
			t.Fatal("other service changed")
		}
	}
	j, _ := s.Load(context.Background())
	if j.Active != nil || j.Completed[r.OperationID].Phase != Committed {
		t.Fatal("terminal receipt absent")
	}
	rec, err = c.Begin(context.Background(), r)
	if err != nil || rec.Phase != Committed || len(f.trace) != len(want) {
		t.Fatal("duplicate applied")
	}
	conflict := r
	conflict.ReleaseID = "other"
	if _, err = c.Begin(context.Background(), conflict); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}
func TestUpdateInterruptionRequiresProofThenRollback(t *testing.T) {
	c, _, s, f, r := setup()
	before := copyValue(f.state)
	f.fail = Step{Action: Install, ServiceID: "alpha"}
	f.failAfter = true
	rec, err := c.Begin(context.Background(), r)
	if !errors.Is(err, ErrRecovery) || rec.Pending == nil || rec.Phase != RecoveryRequired {
		t.Fatal(rec.Phase, err)
	}
	n := len(f.trace)
	if _, err = c.Recover(context.Background(), r); !errors.Is(err, ErrRecovery) || len(f.trace) != n {
		t.Fatal("unknown replay", err)
	}
	f.resolve = Applied
	f.fail = Step{}
	rec, err = c.Recover(context.Background(), r)
	if err != nil || rec.Phase != RolledBack {
		t.Fatal(rec.Phase, err)
	}
	for _, id := range []string{"alpha", "beta"} {
		if f.state[id].Identity != before[id].Identity || !healthy(f.state[id]) {
			t.Fatal("old target not restored")
		}
	}
	for _, id := range []string{"base", "external"} {
		if f.state[id] != before[id] {
			t.Fatal("external changed")
		}
	}
	j, _ := s.Load(context.Background())
	if j.Active != nil || j.Completed[r.OperationID].Phase != RolledBack {
		t.Fatal("no rollback receipt")
	}
	for _, step := range f.trace[n:] {
		if !step.Rollback {
			t.Fatal("forward replay")
		}
	}
}
func TestUpdateRollbackInterruptionNoReplay(t *testing.T) {
	c, _, _, f, r := setup()
	f.fail = Step{Action: Install, ServiceID: "alpha"}
	f.failAfter = true
	if _, err := c.Begin(context.Background(), r); !errors.Is(err, ErrRecovery) {
		t.Fatal(err)
	}
	f.resolve = Applied
	f.fail = Step{Action: Restore, ServiceID: "alpha", Rollback: true}
	if _, err := c.Recover(context.Background(), r); !errors.Is(err, ErrRecovery) {
		t.Fatal(err)
	}
	n := len(f.trace)
	f.fail = Step{}
	rec, err := c.Recover(context.Background(), r)
	if err != nil || rec.Phase != RolledBack {
		t.Fatal(rec.Phase, err)
	}
	for _, step := range f.trace[n:] {
		if step.Action == Stop || step == (Step{Action: Restore, ServiceID: "alpha", Rollback: true}) {
			t.Fatal("rollback replay")
		}
	}
}
func TestUpdateBusyAndDenied(t *testing.T) {
	c, a, _, f, r := setup()
	unknown := r
	unknown.ModuleID = "not-approved"
	if _, err := c.Begin(context.Background(), unknown); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	unauthorized := r
	unauthorized.ReleaseID = "unapproved"
	if _, err := c.Begin(context.Background(), unauthorized); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	invalid := r
	invalid.OperationID = "../command"
	if _, err := c.Begin(context.Background(), invalid); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	a.deny = true
	if _, err := c.Begin(context.Background(), r); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	a.deny = false
	f.entered = make(chan struct{})
	f.proceed = make(chan struct{})
	entered, proceed := f.entered, f.proceed
	done := make(chan error, 1)
	go func() { _, err := c.Begin(context.Background(), r); done <- err }()
	<-entered
	second := r
	second.OperationID = "second"
	second.ModuleID = "external"
	if _, err := c.Begin(context.Background(), second); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	close(proceed)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
func TestUpdateConcurrentDependencyAndOtherPIDFailClosed(t *testing.T) {
	c, a, _, f, r := setup()
	v := a.m.Services["external"]
	v.DependsOn = append(v.DependsOn, "beta")
	a.m.Services["external"] = v
	if _, err := c.Begin(context.Background(), r); !errors.Is(err, ErrDenied) || len(f.trace) != 0 {
		t.Fatal(err)
	}
	v.DependsOn = []string{"base"}
	a.m.Services["external"] = v
	f.unrelatedChange = true
	if _, err := c.Begin(context.Background(), r); !errors.Is(err, ErrRecovery) {
		t.Fatal(err)
	}
	n := len(f.trace)
	if _, err := c.Recover(context.Background(), r); !errors.Is(err, ErrRecovery) || len(f.trace) != n {
		t.Fatal("changed unrelated service did not block recovery")
	}
}
func TestUpdateCASBeforeEffectAndAfterEffect(t *testing.T) {
	c, _, s, f, r := setup()
	s.rejectAt = 2 // fail durable Backup intent; effect must never happen.
	if _, err := c.Begin(context.Background(), r); !errors.Is(err, ErrConflict) || len(f.trace) != 0 {
		t.Fatal(err)
	}
	s.rejectAt = 0
	if rec, err := c.Recover(context.Background(), r); err != nil || rec.Phase != RolledBack {
		t.Fatal(rec.Phase, err)
	}
	c, _, s, f, r = setup()
	s.rejectAt = 3 // after Backup applied, completion CAS unknown.
	if _, err := c.Begin(context.Background(), r); !errors.Is(err, ErrConflict) || len(f.trace) != 1 {
		t.Fatal(err)
	}
	s.rejectAt = 0
	if _, err := c.Recover(context.Background(), r); !errors.Is(err, ErrRecovery) || len(f.trace) != 1 {
		t.Fatal("repeated ambiguous backup")
	}
	f.resolve = Applied
	if rec, err := c.Recover(context.Background(), r); err != nil || rec.Phase != RolledBack || len(f.trace) != 1 {
		t.Fatal(rec.Phase, err)
	}
}

func allowDependent(a *auth, f *fake) {
	v := a.m.Services["external"]
	v.DependsOn = append(v.DependsOn, "beta")
	v.ToleratesProviderRestart = []string{"beta"}
	a.m.Services["external"] = v
	f.provider = "beta"
	f.dependent = "external"
}
func TestUpdateApprovedRunningDependentTransientReadiness(t *testing.T) {
	c, a, _, f, r := setup()
	allowDependent(a, f)
	before := f.state["external"]
	rec, err := c.Begin(context.Background(), r)
	if err != nil || rec.Phase != Committed {
		t.Fatal(rec.Phase, err)
	}
	if !reflect.DeepEqual(rec.Plan.TransientDependents, []string{"external"}) || f.state["external"] != before {
		t.Fatal("dependent instance changed")
	}
	for _, step := range f.trace {
		if step.ServiceID == "external" {
			t.Fatal("dependent mutated")
		}
	}
}
func TestUpdateApprovedDependentRecoversOnRollback(t *testing.T) {
	c, a, _, f, r := setup()
	allowDependent(a, f)
	before := f.state["external"]
	f.fail = Step{Action: Install, ServiceID: "alpha"}
	f.failAfter = true
	if _, err := c.Begin(context.Background(), r); !errors.Is(err, ErrRecovery) {
		t.Fatal(err)
	}
	if f.state["external"].Healthy {
		t.Fatal("dependent never degraded")
	}
	f.resolve = Applied
	f.fail = Step{}
	rec, err := c.Recover(context.Background(), r)
	if err != nil || rec.Phase != RolledBack || f.state["external"] != before {
		t.Fatal(rec.Phase, err)
	}
}
func TestUpdateDependentMissingPIDOrNeverReadyHolds(t *testing.T) {
	for name, mutate := range map[string]func(*fake){
		"missing":          func(f *fake) { f.dependentMissing = true },
		"pid changed":      func(f *fake) { f.dependentPIDChange = true },
		"never ready":      func(f *fake) { f.dependentNeverReady = true },
		"unrelated health": func(f *fake) { f.unrelatedHealthDown = true },
	} {
		t.Run(name, func(t *testing.T) {
			c, a, _, f, r := setup()
			allowDependent(a, f)
			mutate(f)
			c.Budget = 150 * time.Millisecond
			rec, err := c.Begin(context.Background(), r)
			if !errors.Is(err, ErrRecovery) || rec.Phase != RecoveryRequired {
				t.Fatal(rec.Phase, err)
			}
			for _, step := range f.trace {
				if step.Action == CommitNew || step.ServiceID == "external" {
					t.Fatal("unverified dependent committed or changed")
				}
			}
		})
	}
}
func TestUpdateProtectedDependencyEdgesAndIntentionalStop(t *testing.T) {
	c, a, _, f, r := setup()
	allowDependent(a, f)
	v := a.m.Services["external"]
	v.ToleratesProviderRestart = append(v.ToleratesProviderRestart, "unrelated")
	a.m.Services["external"] = v
	if _, err := c.Begin(context.Background(), r); !errors.Is(err, ErrDenied) || len(f.trace) != 0 {
		t.Fatal("undeclared edge", err)
	}
	v.ToleratesProviderRestart = nil
	v.IntentionallyStopped = true
	a.m.Services["external"] = v
	old := f.state["external"]
	old.Healthy = false
	old.Running = false
	old.PID = 0
	old.Epoch = ""
	f.state["external"] = old
	f.dependent = ""
	rec, err := c.Begin(context.Background(), r)
	if err != nil || rec.Phase != Committed || f.state["external"] != old || len(rec.Plan.TransientDependents) != 0 {
		t.Fatal(rec.Phase, err)
	}
}
func TestUpdateTransitiveDependencyRequiresEveryEdge(t *testing.T) {
	c, a, _, f, r := setup()
	// base is a target-independent service, remodel it as an external
	// grandchild using an independent new service to avoid dependency cycles.
	allowDependent(a, f)
	mod := a.m.Modules["external"]
	mod.Services = append(mod.Services, "grandchild")
	release := mod.Releases["release"]
	release.Artifacts["grandchild"] = Artifact{ServiceID: "grandchild", Identity: ident("new", "b")}
	mod.Releases["release"] = release
	a.m.Modules["external"] = mod
	a.m.Services["grandchild"] = Service{ID: "grandchild", Domain: "user", ModuleID: "external", DependsOn: []string{"external"}}
	f.state["grandchild"] = Witness{Known: true, Running: true, Healthy: true, PID: 99, Epoch: "old-epoch", Identity: ident("old", "a")}
	if _, err := c.Begin(context.Background(), r); !errors.Is(err, ErrDenied) || len(f.trace) != 0 {
		t.Fatal("unapproved transitive edge", err)
	}
	v := a.m.Services["grandchild"]
	v.ToleratesProviderRestart = []string{"external"}
	a.m.Services["grandchild"] = v
	rec, err := c.Begin(context.Background(), r)
	if err != nil || !reflect.DeepEqual(rec.Plan.TransientDependents, []string{"external", "grandchild"}) {
		t.Fatal(rec.Phase, err)
	}
}

func TestProtectedOnlyModuleIncludedButNeverUpdateTarget(t *testing.T) {
	ctl, a, _, f, r := setup()
	ext := a.m.Modules["external"]
	ext.ProtectedOnly = true
	ext.Releases = nil
	a.m.Modules["external"] = ext
	before := copyValue(f.state)
	denied := Request{OperationID: "op-invalid", ModuleID: "external", ReleaseID: "release"}
	if _, e := ctl.Begin(context.Background(), denied); !errors.Is(e, ErrDenied) || len(f.trace) != 0 {
		t.Fatal("protected-only dependency admitted as a target", e)
	}
	if rec, e := ctl.Begin(context.Background(), r); e != nil || rec.Phase != Committed || f.state["base"] != before["base"] || f.state["external"] != before["external"] {
		t.Fatal("protected dependencies not preserved", e)
	}
}
