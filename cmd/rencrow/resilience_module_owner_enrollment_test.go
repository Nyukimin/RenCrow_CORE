package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"strings"
	"testing"
	"time"
)

func fixtureEnrolledOwner(t *testing.T) (resilienceModuleBrokerPolicy, *ecdsa.PrivateKey, moduleupdate.PeerIdentity, moduleupdate.OwnerInvocation) {
	t.Helper()
	_, _, _, s := bridgeFixture(t)
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	der, e := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if e != nil {
		t.Fatal(e)
	}
	p := resilienceModuleBrokerPolicy{Manifest: s.Manifest, Bindings: s.Bindings, Owner: &resilienceModuleEnrolledOwner{UID: 501, Identifier: "com.rencrow.fixture", TeamID: "ABCDEFGHIJ", CDHash: strings.Repeat("a", 40), OwnerIntentPublicKeySPKI: base64.StdEncoding.EncodeToString(der)}}
	peer := moduleupdate.PeerIdentity{UID: 501, AuditSession: "fixture-asid", CodeIdentity: p.Owner.CDHash, ConnectionID: "fixture-connection", Local: true, AuditVerified: true, CodeVerified: true, RestrictedRuntime: true}
	i := moduleupdate.OwnerInvocation{Operation: moduleupdate.OwnerBegin, Request: moduleupdate.Request{OperationID: "op-intent", ModuleID: "core", ReleaseID: "release-v2"}}
	return p, key, peer, i
}
func TestResilienceStackModuleOwnerIntentActualCryptographicVerification(t *testing.T) {
	p, key, peer, invoke := fixtureEnrolledOwner(t)
	load := func() (resilienceModuleBrokerPolicy, error) { return p, nil }
	policy := resilienceModuleOwnerPolicy{load: load}
	v := resilienceModuleOwnerIntent{policy: policy}
	binding, e := policy.Permit(context.Background(), peer, invoke)
	if e != nil {
		t.Fatal(e)
	}
	b, _ := json.Marshal(peer)
	h := sha256.Sum256(b)
	c := moduleupdate.OwnerChallenge{Nonce: strings.Repeat("b", 64), Epoch: "fixture-epoch", PeerBinding: hex.EncodeToString(h[:]), Invocation: invoke, Policy: binding, ExpiresAt: time.Now().Add(time.Minute)}
	digest := sha256.Sum256(c.Bytes())
	sig, e := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if e != nil {
		t.Fatal(e)
	}
	if e = v.VerifyOwnerIntent(context.Background(), peer, c.Bytes(), sig); e != nil {
		t.Fatal(e)
	}
	other := peer
	other.CodeIdentity = strings.Repeat("c", 40)
	if _, e = policy.Permit(context.Background(), other, invoke); e == nil {
		t.Fatal("same UID different code admitted")
	}
	c.Invocation.Request.ReleaseID = "another"
	if e = v.VerifyOwnerIntent(context.Background(), peer, c.Bytes(), sig); e == nil {
		t.Fatal("modified release signature accepted")
	}
	c.Invocation = invoke
	p.BudgetSeconds++
	if e = v.VerifyOwnerIntent(context.Background(), peer, c.Bytes(), sig); e == nil {
		t.Fatal("revoked policy accepted")
	}
}

type modulePeerDeliveryFixture struct {
	p         moduleupdate.PeerIdentity
	connected bool
}

func (f *modulePeerDeliveryFixture) VerifyActualPeer(context.Context) (moduleupdate.PeerIdentity, error) {
	if !f.connected {
		return moduleupdate.PeerIdentity{}, moduleupdate.ErrDenied
	}
	return f.p, nil
}
func TestResilienceStackModuleOwnerLostTerminalReceiptReconcilesSameOperation(t *testing.T) {
	platform, exec, held, _ := fixtureModuleBroker(t)
	p, key, peer, invoke := fixtureEnrolledOwner(t)
	load := platform.loadPolicy
	platform.loadPolicy = func() (resilienceModuleBrokerPolicy, error) {
		actual, e := load()
		actual.Owner = p.Owner
		return actual, e
	}
	// Owner challenge policy uses the same real protected CAS broker policy.
	// Real owner transport policy reads the root-owned policy without owning
	// the lock; the broker revalidates it while holding that shared lock.
	// The fixture load function checks lock ownership, so snapshot immutable
	// protected policy for the simulated transport only.
	unlock, e := platform.lock()
	if e != nil {
		t.Fatal(e)
	}
	fixed, e := platform.loadPolicy()
	unlock()
	if e != nil {
		t.Fatal(e)
	}
	policy := resilienceModuleOwnerPolicy{load: func() (resilienceModuleBrokerPolicy, error) { return fixed, nil }}
	broker, e := moduleupdate.NewOwnerBrokerWithExecutor(platform, policy, resilienceModuleOwnerIntent{policy: policy})
	if e != nil {
		t.Fatal(e)
	}
	first := &modulePeerDeliveryFixture{p: peer, connected: true}
	issue, e := broker.Issue(context.Background(), first, invoke)
	if e != nil {
		t.Fatal(e)
	}
	digest := sha256.Sum256(issue.Bytes())
	sig, e := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if e != nil {
		t.Fatal(e)
	}
	// On the very first durable Pending action after accepted owner/lock,
	// the simulated client disconnects; the authorized operation still owns
	// its durable journal, and the caller never receives its terminal reply.
	disconnects := 0
	exec.onApply = func(s moduleupdate.Step) {
		if disconnects == 0 {
			disconnects++
			first.connected = false
		}
	}
	receipt, e := broker.Execute(context.Background(), first, issue.Nonce, sig)
	if e != nil || receipt.Phase != moduleupdate.Committed || *held || disconnects != 1 {
		t.Fatal("operation did not complete")
	}
	first.connected = false
	effects := len(exec.actions)
	if effects == 0 || exec.repo.state.ModuleUpdateJournal.Active != nil || exec.repo.state.LastPlannedUpdate == nil {
		t.Fatal("no durable receipt")
	}
	// Old nonce/session replay is rejected. A fresh independently verified
	// connection can reconcile the SAME operation ID. No fresh operation,
	// binary replacement, job restart, or administrator input needed.
	if _, e = broker.Execute(context.Background(), first, issue.Nonce, sig); e == nil {
		t.Fatal("old disconnected challenge reused")
	}
	nextPeer := peer
	nextPeer.ConnectionID = "fixture-reconnect"
	next := &modulePeerDeliveryFixture{p: nextPeer, connected: true}
	invoke.Operation = moduleupdate.OwnerRecover
	retry, e := broker.Issue(context.Background(), next, invoke)
	if e != nil {
		t.Fatal(e)
	}
	digest = sha256.Sum256(retry.Bytes())
	sig, e = ecdsa.SignASN1(rand.Reader, key, digest[:])
	if e != nil {
		t.Fatal(e)
	}
	result, e := broker.Execute(context.Background(), next, retry.Nonce, sig)
	if e != nil || result != receipt || len(exec.actions) != effects || *held {
		t.Fatalf("lost receipt reconciliation replayed physical effects: %v %v", result, e)
	}
}
