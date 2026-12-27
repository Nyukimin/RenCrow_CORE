//go:build darwin && cgo

package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate/ownerxpc"
	"golang.org/x/sys/unix"
	"os"
	"strings"
	"testing"
	"time"
)

func enrollmentFixture(t *testing.T) (selfIdentity, string, func([]byte) ([]byte, error), *int) {
	t.Helper()
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	b, e := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if e != nil {
		t.Fatal(e)
	}
	calls := 0
	sign := func(x []byte) ([]byte, error) {
		calls++
		h := sha256.Sum256(x)
		return ecdsa.SignASN1(rand.Reader, k, h[:])
	}
	return selfIdentity{SHA256: strings.Repeat("a", 64), CDHash: strings.Repeat("b", 40)}, base64.StdEncoding.EncodeToString(b), sign, &calls
}
func TestRootEnrollmentOnceExactProof(t *testing.T) {
	self, spki, sign, n := enrollmentFixture(t)
	now := time.Now()
	s := enrollmentOnce{deadline: now.Add(time.Second)}
	nonce := strings.Repeat("c", 64)
	p, e := s.accept("enroll-fixture "+nonce, 123, self, spki, sign, func() time.Time { return now })
	if e != nil || p.PID != 123 || *n != 1 || ownerxpc.VerifyFixtureEnrollmentProof(nonce, 123, self.SHA256, self.CDHash, spki, p.Proof) != nil {
		t.Fatal("exact proof")
	}
	if _, e = s.accept("enroll-fixture "+nonce, 123, self, spki, sign, func() time.Time { return now }); e == nil || *n != 1 {
		t.Fatal("duplicate signed")
	}
}
func TestRootEnrollmentMalformedAndExpiredNeverSign(t *testing.T) {
	for _, line := range []string{"continue-fixture", "enroll-fixture " + strings.Repeat("A", 64), "enroll-fixture  " + strings.Repeat("c", 64), "enroll-fixture " + strings.Repeat("c", 64) + "\nrestore-fixture", "enroll-fixture " + strings.Repeat("c", 63), strings.Repeat("c", 64)} {
		self, spki, sign, n := enrollmentFixture(t)
		now := time.Now()
		s := enrollmentOnce{deadline: now.Add(time.Second)}
		if _, e := s.accept(line, 123, self, spki, sign, func() time.Time { return now }); e == nil || *n != 0 {
			t.Fatal("malformed signed")
		}
	}
	self, spki, sign, n := enrollmentFixture(t)
	now := time.Now()
	s := enrollmentOnce{deadline: now}
	if _, e := s.accept("enroll-fixture "+strings.Repeat("c", 64), 123, self, spki, sign, func() time.Time { return now }); e == nil || *n != 0 {
		t.Fatal("expired signed")
	}
}
func TestRootEnrollmentParentAndPipesDenyNonroot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("nonroot test only")
	}
	if _, e := rootParent(); e == nil {
		t.Fatal("ordinary parent accepted")
	}
	r, w, e := os.Pipe()
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	defer w.Close()
	var st unix.Stat_t
	if unix.Fstat(int(r.Fd()), &st) != nil || privateRootPipe(st) {
		t.Fatal("nonroot pipe accepted")
	}
	if !privateRootPipe(unix.Stat_t{Uid: 0, Mode: unix.S_IFIFO, Nlink: 0}) || privateRootPipe(unix.Stat_t{Uid: 0, Mode: unix.S_IFIFO, Nlink: 1}) {
		t.Fatal("named fifo distinction")
	}
}
func TestRootInstallerPathExact(t *testing.T) {
	if !rootInstallerPath.MatchString("/Library/Application Support/RenCrow/owner-fixture-install-once-ab12/installer") {
		t.Fatal("valid")
	}
	for _, s := range []string{"/tmp/installer", "/Library/Application Support/RenCrow/owner-fixture-install-once-../installer", "/Library/Application Support/RenCrow/owner-fixture-install-once-x/installer/extra"} {
		if rootInstallerPath.MatchString(s) {
			t.Fatal("invalid")
		}
	}
}
