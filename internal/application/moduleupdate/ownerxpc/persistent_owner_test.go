package ownerxpc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

// Every key and authority below is a TEST DOUBLE; no hardware/Keychain/owner
// pathway is implemented by this fixture.
type persistentFixture struct {
	e                                                               PersistentOwnerEnrollment
	p                                                               OwnerClientPin
	k                                                               PersistentKeyEvidence
	private                                                         *ecdsa.PrivateKey
	consumed                                                        map[PersistentIntentBinding]bool
	consumeCalls, signCalls                                         int
	refuse, alterBinding, rotateAfterConsume, rotateKeyAfterConsume bool
}

func (f *persistentFixture) VerifyPersistentEnrollment(context.Context) (PersistentOwnerEnrollment, error) {
	return f.e, nil
}
func (f *persistentFixture) VerifyClientPin(context.Context) (OwnerClientPin, error) { return f.p, nil }
func (f *persistentFixture) VerifyKey(context.Context) (PersistentKeyEvidence, error) {
	return f.k, nil
}
func (f *persistentFixture) ConsumeAuthorizedIntent(_ context.Context, b PersistentIntentBinding) (PersistentIntentBinding, error) {
	f.consumeCalls++
	if f.refuse || f.consumed[b] {
		return PersistentIntentBinding{}, errClient
	}
	f.consumed[b] = true
	if f.alterBinding {
		b.ChallengeSHA256 = strings.Repeat("e", 64)
	}
	if f.rotateAfterConsume {
		f.e.IntentAuthorityRevision = "other"
	}
	if f.rotateKeyAfterConsume {
		f.k.ExactClientAccessOnly = false
	}
	return b, nil
}
func (f *persistentFixture) SignAuthorizedChallenge(_ context.Context, c moduleupdate.OwnerChallenge) ([]byte, error) {
	f.signCalls++
	h := sha256.Sum256(c.Bytes())
	return ecdsa.SignASN1(rand.Reader, f.private, h[:])
}
func persistentTestSetup(t *testing.T) (*persistentFixture, moduleupdate.OwnerChallenge) {
	t.Helper()
	p, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	spki := func(k *ecdsa.PublicKey) string {
		raw, err := x509.MarshalPKIXPublicKey(k)
		if err != nil {
			t.Fatal(err)
		}
		return base64.StdEncoding.EncodeToString(raw)
	}
	e := PersistentOwnerEnrollment{Client: Enrollment{UID: 501, Identifier: "com.example.owner", TeamID: "ABCD123456", CDHash: strings.Repeat("a", 40), Revision: "owner-rev1"}, OwnerSPKI: spki(&p.PublicKey), ReleaseSignerSPKI: spki(&r.PublicKey), IntentAuthorityRevision: "authority1"}
	pin := OwnerClientPin{BrokerIdentifier: "com.example.broker", BrokerTeamID: "ABCD123456", BrokerCDHash: strings.Repeat("b", 40), OwnerCDHash: e.Client.CDHash, OwnerUID: 501, Policy: moduleupdate.OwnerPolicyBinding{Revision: "rev1", ManifestSHA256: strings.Repeat("c", 64)}}
	f := &persistentFixture{e: e, p: pin, k: PersistentKeyEvidence{OwnerSPKI: e.OwnerSPKI, Client: e.Client, SecureEnclave: true, DeviceOnly: true, Persistent: true, NonExportable: true, ExactClientAccessOnly: true}, private: p, consumed: map[PersistentIntentBinding]bool{}}
	c := moduleupdate.OwnerChallenge{Nonce: strings.Repeat("d", 64), Epoch: strings.Repeat("e", 64), PeerBinding: strings.Repeat("f", 64), Invocation: moduleupdate.OwnerInvocation{Operation: moduleupdate.OwnerBegin, Request: moduleupdate.Request{OperationID: "op", ModuleID: "core", ReleaseID: "release"}}, Policy: pin.Policy, ExpiresAt: time.Now().Add(20 * time.Second)}
	return f, c
}
func TestPersistentOwnerContract(t *testing.T) {
	cases := []struct {
		name   string
		modify func(*persistentFixture, *moduleupdate.OwnerChallenge)
	}{
		{"owner consent absent", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.refuse = true }},
		{"altered intent", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.alterBinding = true }},
		{"expired", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { c.ExpiresAt = time.Now().Add(-time.Second) }},
		{"wrong policy", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { c.Policy.Revision = "other" }},
		{"same UID different code", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) {
			f.e.Client.CDHash = strings.Repeat("9", 40)
		}},
		{"fixture owner", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) {
			f.e.Client.Identifier = "com.rencrow.owner-module-update.fixture.client"
		}},
		{"adhoc owner", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.e.Client.Mode = "adhoc-exact-fixture" }},
		{"release signer same key", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.e.ReleaseSignerSPKI = f.e.OwnerSPKI }},
		{"software key", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.k.SecureEnclave = false }},
		{"syncable key", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.k.DeviceOnly = false }},
		{"ephemeral key", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.k.Persistent = false }},
		{"exportable key", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.k.NonExportable = false }},
		{"same UID arbitrary application access", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.k.ExactClientAccessOnly = false }},
		{"revoked after intent", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.rotateAfterConsume = true }},
		{"ACL changed after intent", func(f *persistentFixture, c *moduleupdate.OwnerChallenge) { f.rotateKeyAfterConsume = true }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, c := persistentTestSetup(t)
			tc.modify(f, &c)
			s, err := NewPersistentOwnerSigner(f, f, f, f)
			if err != nil {
				t.Fatal(err)
			}
			proof, err := s.SignApprovedOwnerUpdate(context.Background(), c.Invocation, c)
			if err == nil || len(proof) > 0 || f.signCalls != 0 {
				t.Fatal("denial signed or returned proof")
			}
		})
	}
	t.Run("authorized exact challenge; single-use across signer instances", func(t *testing.T) {
		f, c := persistentTestSetup(t)
		s, _ := NewPersistentOwnerSigner(f, f, f, f)
		proof, err := s.SignApprovedOwnerUpdate(context.Background(), c.Invocation, c)
		h := sha256.Sum256(c.Bytes())
		if err != nil || !ecdsa.VerifyASN1(&f.private.PublicKey, h[:], proof) || f.signCalls != 1 {
			t.Fatal("exact proof rejected")
		}
		s, _ = NewPersistentOwnerSigner(f, f, f, f)
		if proof, err = s.SignApprovedOwnerUpdate(context.Background(), c.Invocation, c); err == nil || len(proof) != 0 || f.signCalls != 1 {
			t.Fatal("replay signed")
		}
	})
	t.Run("operation substitution", func(t *testing.T) {
		f, c := persistentTestSetup(t)
		s, _ := NewPersistentOwnerSigner(f, f, f, f)
		i := c.Invocation
		i.Request.ReleaseID = "other"
		if _, err := s.SignApprovedOwnerUpdate(context.Background(), i, c); err == nil || f.consumeCalls != 0 || f.signCalls != 0 {
			t.Fatal("substitution accepted")
		}
	})
	t.Run("different signer bytes rejected", func(t *testing.T) {
		f, c := persistentTestSetup(t)
		f.private, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		s, _ := NewPersistentOwnerSigner(f, f, f, f)
		if proof, err := s.SignApprovedOwnerUpdate(context.Background(), c.Invocation, c); err == nil || len(proof) != 0 {
			t.Fatal("wrong signature returned")
		}
	})
	t.Run("no default authority", func(t *testing.T) {
		f, _ := persistentTestSetup(t)
		if _, err := NewPersistentOwnerSigner(f, f, nil, f); err == nil {
			t.Fatal("missing independent authority accepted")
		}
	})
}
