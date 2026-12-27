//go:build darwin && cgo

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"os"
	"testing"
)

func TestFixedFixtureScope(t *testing.T) {
	begin := invocation(moduleupdate.OwnerBegin, false)
	recover := invocation(moduleupdate.OwnerRecover, false)
	if begin.Request.OperationID != "fixture-first-acceptance" || begin.Request.ModuleID != "fixture" || begin.Request.ReleaseID != "fixture-v2" || recover.Request != begin.Request {
		t.Fatal("invalid scope")
	}
	failure := failureInvocation(moduleupdate.OwnerBegin)
	fr := failureInvocation(moduleupdate.OwnerRecover)
	if failure.Request.OperationID != "fixture-failure-acceptance" || failure.Request.ModuleID != "fixture" || failure.Request.ReleaseID != "fixture-v2" || fr.Request != failure.Request {
		t.Fatal("invalid failure scope")
	}
	restore := invocation(moduleupdate.OwnerBegin, true)
	rr := invocation(moduleupdate.OwnerRecover, true)
	if restore.Request.OperationID != "fixture-restore" || restore.Request.ReleaseID != "fixture-v1" || rr.Request != restore.Request {
		t.Fatal("invalid restore")
	}
}
func TestPublicEnrollmentFingerprintToy(t *testing.T) {
	// In-memory toy key only; never call native hardware generation or signing.
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	b, e := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if e != nil {
		t.Fatal(e)
	}
	h := sha256.Sum256(b)
	if spkiFingerprint(base64.StdEncoding.EncodeToString(b)) != hex.EncodeToString(h[:]) {
		t.Fatal("public fingerprint")
	}
}
func TestUnsignedTestExecutableRejected(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("nonroot only")
	}
	if _, e := actualSelf(true); e == nil {
		t.Fatal("unhardened ad-hoc test image accepted")
	}
	if _, e := actualSelf(false); e == nil {
		t.Fatal("uninstalled test image accepted as signed fixture client")
	}
}
