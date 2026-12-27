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
