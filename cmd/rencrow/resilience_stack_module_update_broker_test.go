package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

type fixtureModuleVerifier func(context.Context, resilienceModuleBrokerRequest) error

func (f fixtureModuleVerifier) VerifyModuleRequest(ctx context.Context, r resilienceModuleBrokerRequest) error {
	return f(ctx, r)
}

type fixtureModuleFactory func(context.Context, resilienceModuleBrokerPolicy, *resilienceModuleJournalStore, moduleupdate.Request) (moduleupdate.Executor, error)

func (f fixtureModuleFactory) PrepareModuleExecutor(ctx context.Context, p resilienceModuleBrokerPolicy, s *resilienceModuleJournalStore, r moduleupdate.Request) (moduleupdate.Executor, error) {
	return f(ctx, p, s, r)
}
func fixtureModuleBroker(t *testing.T) (resilienceModuleBroker, *bridgeExecutor, *bool, *int) {
	t.Helper()
	_, _, exec, store := bridgeFixture(t)
	hash, e := resilienceStackPlanSHA256(store.Plan)
	if e != nil {
		t.Fatal(e)
	}
	p := resilienceModuleBrokerPolicy{Schema: resilienceModuleBrokerSchema, LaunchPlanSHA256: hash, Manifest: store.Manifest, Bindings: store.Bindings, BudgetSeconds: 30}
	held := false
	authCalls := 0
	broker := resilienceModuleBroker{uid: func() int { return 0 }, lock: func() (func(), error) {
		if held {
			return nil, moduleupdate.ErrBusy
		}
		held = true
		return func() { held = false }, nil
	}, maintenance: func() (bool, error) { return false, nil },
		loadPlan: func() (resilienceStackPlan, error) {
			if !held {
				t.Fatal("plan read before monitor lock")
			}
			return store.Plan, nil
		},
		loadPolicy: func() (resilienceModuleBrokerPolicy, error) {
			if !held {
				t.Fatal("policy read before monitor lock")
			}
			return p, nil
		},
		repository: store.Repository, operator: store.Operator, witness: store.Witness, now: time.Now,
		verifier: fixtureModuleVerifier(func(context.Context, resilienceModuleBrokerRequest) error {
			authCalls++
			return nil
		}),
		factory: fixtureModuleFactory(func(_ context.Context, _ resilienceModuleBrokerPolicy, s *resilienceModuleJournalStore, r moduleupdate.Request) (moduleupdate.Executor, error) {
			if !held || s.Repository != store.Repository {
				t.Fatal("executor prepared without exact protected store")
			}
			return exec, nil
		})}
	return broker, exec, &held, &authCalls
}

func TestResilienceStackModuleBrokerRejectsExtraOrAmbiguousFields(t *testing.T) {
	good := `{"action":"begin","operation_id":"op-1","module_id":"core","release_id":"release-v2"}`
	r, e := decodeResilienceModuleBrokerRequest(strings.NewReader(good))
	if e != nil || r.ModuleID != "core" {
		t.Fatal(e)
	}
	for _, s := range []string{good + `{}`, strings.Replace(good, `"module_id":"core"`, `"module_id":"core","module_id":"llm"`, 1), strings.Replace(good, `"module_id":"core"`, `"module_id":"/tmp/core"`, 1), strings.Replace(good, `"action":"begin"`, `"action":"sudo"`, 1), strings.Replace(good, `"action":"begin"`, `"action":"begin","path":"/bin/sh"`, 1), strings.Repeat(" ", 2049), strings.Replace(good, `"release-v2"`, `null`, 1)} {
		if _, e = decodeResilienceModuleBrokerRequest(strings.NewReader(s)); !errors.Is(e, moduleupdate.ErrInvalid) {
			t.Fatal("unsafe request accepted")
		}
	}
}
func TestResilienceStackModuleBrokerActualSharedScopeAndIdempotence(t *testing.T) {
	b, exec, held, auth := fixtureModuleBroker(t)
	r := resilienceModuleBrokerRequest{Action: "begin", OperationID: "op-broker", ModuleID: "core", ReleaseID: "release-v2"}
	answer, e := b.Handle(context.Background(), r)
	if e != nil || answer.Phase != moduleupdate.Committed || *held || *auth != 2 {
		t.Fatalf("broker failed %v %v", answer.Phase, e)
	}
	effects := len(exec.actions)
	answer, e = b.Handle(context.Background(), r)
	if e != nil || answer.Phase != moduleupdate.Committed || len(exec.actions) != effects || *auth != 4 || *held {
		t.Fatal("duplicate caused effect or skipped owner authentication")
	}
}
func TestResilienceStackModuleBrokerFailClosedBeforeEffect(t *testing.T) {
	for _, name := range []string{"nonroot", "unverified-peer", "busy", "global-maintenance", "wrong-release", "changed-plan-hash", "policy-race", "no-executor"} {
		t.Run(name, func(t *testing.T) {
			b, exec, held, _ := fixtureModuleBroker(t)
			r := resilienceModuleBrokerRequest{Action: "begin", OperationID: "op-refused", ModuleID: "core", ReleaseID: "release-v2"}
			switch name {
			case "nonroot":
				b.uid = func() int { return 501 }
			case "unverified-peer":
				b.verifier = fixtureModuleVerifier(func(context.Context, resilienceModuleBrokerRequest) error { return moduleupdate.ErrDenied })
			case "busy":
				b.lock = func() (func(), error) { return nil, moduleupdate.ErrBusy }
			case "global-maintenance":
				b.maintenance = func() (bool, error) { return true, nil }
			case "wrong-release":
				r.ReleaseID = "not-allowed"
			case "changed-plan-hash":
				base := b.loadPolicy
				b.loadPolicy = func() (resilienceModuleBrokerPolicy, error) {
					p, e := base()
					p.LaunchPlanSHA256 = strings.Repeat("e", 64)
					return p, e
				}
			case "policy-race":
				base := b.loadPolicy
				n := 0
				b.loadPolicy = func() (resilienceModuleBrokerPolicy, error) {
					p, e := base()
					n++
					if n == 2 {
						p.BudgetSeconds++
					}
					return p, e
				}
			case "no-executor":
				b.factory = fixtureModuleFactory(func(context.Context, resilienceModuleBrokerPolicy, *resilienceModuleJournalStore, moduleupdate.Request) (moduleupdate.Executor, error) {
					return nil, nil
				})
			}
			if _, e := b.Handle(context.Background(), r); e == nil || len(exec.actions) != 0 || *held || exec.repo.state.PlannedUpdate != nil {
				t.Fatalf("dangerous operation admitted: %v", e)
			}
		})
	}
}

func TestResilienceStackModuleBrokerBoundOwnerProofInsideSharedLock(t *testing.T) {
	b, exec, held, _ := fixtureModuleBroker(t)
	// Obtain the same protected policy as the installed OwnerPolicy would.
	// The test uses the lock fixture only; never acquires the real root lock.
	unlock, e := b.lock()
	if e != nil {
		t.Fatal(e)
	}
	p, e := b.loadPolicy()
	unlock()
	if e != nil {
		t.Fatal(e)
	}
	binding, e := moduleOwnerPolicyBinding(p)
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	invoke := moduleupdate.OwnerInvocation{Operation: moduleupdate.OwnerBegin, Request: moduleupdate.Request{OperationID: "op-exact-proof", ModuleID: "core", ReleaseID: "release-v2"}}
	recheck := func(context.Context) error {
		calls++
		if calls == 1 && *held {
			t.Fatal("peer should first be checked before lock")
		}
		if calls == 2 && !*held {
			t.Fatal("peer not checked after shared lock")
		}
		return nil
	}
	wrong := binding
	wrong.Revision = "policy-" + strings.Repeat("e", 64)
	if _, e = b.ExecuteOwnerInvocation(context.Background(), invoke, wrong, recheck); e == nil || len(exec.actions) != 0 || *held {
		t.Fatal("nonmatching owner policy admitted")
	}
	calls = 0
	if phase, e := b.ExecuteOwnerInvocation(context.Background(), invoke, binding, recheck); e != nil || phase != moduleupdate.Committed || calls != 2 || *held {
		t.Fatalf("valid owner proof did not bind exact shared transaction: %s %v", phase, e)
	}
}
