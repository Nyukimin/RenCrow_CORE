package ownerxpc

import (
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/hex"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

// PersistentOwnerEnrollment is the public-only record of one explicit root
// authorized enrollment. It must be read from root-protected policy by the
// installed verifier, never populated from request/CLI arguments or inferred
// from a keychain label. Distinct release signing authority cannot grant owner
// intent. The exact user intent authority is a separate trust boundary.
type PersistentOwnerEnrollment struct {
	Client                       Enrollment
	OwnerSPKI, ReleaseSignerSPKI string
	IntentAuthorityRevision      string
}

// PersistentKeyEvidence must come from the native keychain implementation
// verifying the actual retrieved key and its effective ACL/access group. The
// flags are NOT attestation, and there must be no request decoder for them.
// Device-only persistence, hardware token and nonexportability are different
// properties from authorization of an exact signing client.
type PersistentKeyEvidence struct {
	OwnerSPKI                                                                   string
	Client                                                                      Enrollment
	SecureEnclave, DeviceOnly, Persistent, NonExportable, ExactClientAccessOnly bool
}

type PersistentEnrollmentVerifier interface {
	VerifyPersistentEnrollment(context.Context) (PersistentOwnerEnrollment, error)
}

// PersistentOwnerKey has no raw-sign method. Native implementation must
// retrieve only the enrolled hardware key; no creation, UI interaction,
// password storage, software fallback, arbitrary bytes or export at runtime.
// It must revalidate exact installed client identity and key access policy.
type PersistentOwnerKey interface {
	VerifyKey(context.Context) (PersistentKeyEvidence, error)
	SignAuthorizedChallenge(context.Context, moduleupdate.OwnerChallenge) ([]byte, error)
}

// PersistentIntentBinding is the exact independently authenticated owner
// approval, not a permission inferred from identity, a valid release signature,
// user-supplied operation ID, or the same UID bearer. This also binds the
// current enrollment and root release policy to the single-use challenge.
type PersistentIntentBinding struct {
	EnrollmentRevision, AuthorityRevision string
	ChallengeSHA256                       string
	Invocation                            moduleupdate.OwnerInvocation
	Policy                                moduleupdate.OwnerPolicyBinding
}

// PersistentIntentAuthority is the missing production bridge to the canonical
// authenticated owner channel. Its implementation must check the exact
// invocation against real owner consent or a root-enrolled standing allowlist,
// recheck current revocation/policy and atomically/durably consume this
// challenge before returning the matching binding. A failed or uncertain
// consume must deny. It must reject replay across client restart and policy
// changes; a generic local-agent token is not independent authorization.
// No adapter/default grant is supplied here.
type PersistentIntentAuthority interface {
	ConsumeAuthorizedIntent(context.Context, PersistentIntentBinding) (PersistentIntentBinding, error)
}

type persistentOwnerSigner struct {
	enrollment PersistentEnrollmentVerifier
	pins       OwnerClientPinVerifier
	intents    PersistentIntentAuthority
	key        PersistentOwnerKey
}

// NewPersistentOwnerSigner wires trusted native/enrollment/intent adapters.
// There is deliberately no standalone persistent-key CLI or default adapter.
func NewPersistentOwnerSigner(e PersistentEnrollmentVerifier, p OwnerClientPinVerifier, i PersistentIntentAuthority, k PersistentOwnerKey) (ProtectedOwnerSigner, error) {
	if e == nil || p == nil || i == nil || k == nil {
		return nil, errClient
	}
	return &persistentOwnerSigner{e, p, i, k}, nil
}

func persistentEnrollmentKey(e PersistentOwnerEnrollment, p OwnerClientPin) (*ecdsa.PublicKey, error) {
	if !validPin(p) || p.BrokerIdentifier == "com.rencrow.owner-module-update.fixture.broker" ||
		e.Client.Identifier == "com.rencrow.owner-module-update.fixture.client" ||
		(e.Client.Mode != "" && e.Client.Mode != "apple-signed") ||
		e.Client.UID != p.OwnerUID || e.Client.CDHash != p.OwnerCDHash ||
		!canonicalID.MatchString(e.Client.Revision) || !canonicalID.MatchString(e.IntentAuthorityRevision) ||
		e.OwnerSPKI == e.ReleaseSignerSPKI {
		return nil, errClient
	}
	if _, err := e.Client.requirement(); err != nil {
		return nil, errClient
	}
	pub, err := fixtureEnrollmentPublicKey(e.OwnerSPKI)
	if err != nil {
		return nil, errClient
	}
	release, err := fixtureEnrollmentPublicKey(e.ReleaseSignerSPKI)
	if err != nil || (pub.X.Cmp(release.X) == 0 && pub.Y.Cmp(release.Y) == 0) {
		return nil, errClient
	}
	return pub, nil
}

func persistentKeyMatches(k PersistentKeyEvidence, e PersistentOwnerEnrollment) bool {
	return k.Client == e.Client && k.OwnerSPKI == e.OwnerSPKI && k.SecureEnclave && k.DeviceOnly && k.Persistent && k.NonExportable && k.ExactClientAccessOnly
}
func challengeLive(ctx context.Context, c moduleupdate.OwnerChallenge) bool {
	now := time.Now()
	return ctx != nil && ctx.Err() == nil && c.ExpiresAt.After(now) && c.ExpiresAt.Sub(now) <= 30*time.Second
}

func (s *persistentOwnerSigner) SignApprovedOwnerUpdate(ctx context.Context, i moduleupdate.OwnerInvocation, c moduleupdate.OwnerChallenge) ([]byte, error) {
	deny := func() ([]byte, error) { return nil, errClient }
	if s == nil || !challengeLive(ctx, c) || !validInvocation(i) || c.Invocation != i ||
		!hex64.MatchString(c.Nonce) || !hex64.MatchString(c.Epoch) || !hex64.MatchString(c.PeerBinding) {
		return deny()
	}
	ctx, cancel := context.WithDeadline(ctx, c.ExpiresAt)
	defer cancel()
	p, err := s.pins.VerifyClientPin(ctx)
	if err != nil || p.Policy != c.Policy {
		return deny()
	}
	e, err := s.enrollment.VerifyPersistentEnrollment(ctx)
	if err != nil {
		return deny()
	}
	pub, err := persistentEnrollmentKey(e, p)
	if err != nil {
		return deny()
	}
	k, err := s.key.VerifyKey(ctx)
	if err != nil || !persistentKeyMatches(k, e) {
		return deny()
	}
	h := sha256.Sum256(c.Bytes())
	b := PersistentIntentBinding{e.Client.Revision, e.IntentAuthorityRevision, hex.EncodeToString(h[:]), i, c.Policy}
	authorized, err := s.intents.ConsumeAuthorizedIntent(ctx, b)
	if err != nil || authorized != b || !challengeLive(ctx, c) {
		return deny()
	}
	// Recheck after durably consuming the exact intent. No signing happens
	// against a replaced/revoked enrollment, policy, or substituted key.
	p2, err := s.pins.VerifyClientPin(ctx)
	if err != nil || p2 != p {
		return deny()
	}
	e2, err := s.enrollment.VerifyPersistentEnrollment(ctx)
	if err != nil || e2 != e {
		return deny()
	}
	k2, err := s.key.VerifyKey(ctx)
	if err != nil || k2 != k || !challengeLive(ctx, c) {
		return deny()
	}
	proof, err := s.key.SignAuthorizedChallenge(ctx, c)
	if err != nil || !canonicalP256DER(proof) || !ecdsa.VerifyASN1(pub, h[:], proof) || !challengeLive(ctx, c) {
		return deny()
	}
	p3, err := s.pins.VerifyClientPin(ctx)
	if err != nil || p3 != p {
		return deny()
	}
	e3, err := s.enrollment.VerifyPersistentEnrollment(ctx)
	if err != nil || e3 != e || !challengeLive(ctx, c) {
		return deny()
	}
	return proof, nil
}

var _ ProtectedOwnerSigner = (*persistentOwnerSigner)(nil)
