package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"time"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
)

// These are public verification materials enrolled by the one-time approved
// installer, not secrets. No endpoint accepts installation or enrollment from
// the ordinary automation client. The native transport independently verifies
// the actual installed signed/hardened owner executable.
type resilienceModuleEnrolledOwner struct {
	Mode                     string `json:"mode,omitempty"`
	ArtifactSHA256           string `json:"artifact_sha256,omitempty"`
	UID                      uint32 `json:"uid"`
	Identifier               string `json:"identifier"`
	TeamID                   string `json:"team_id"`
	CDHash                   string `json:"cdhash"`
	OwnerIntentPublicKeySPKI string `json:"owner_intent_public_key_spki"`
}

var moduleOwnerIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.-]{0,127}$`)
var moduleOwnerTeam = regexp.MustCompile(`^[A-Z0-9]{10}$`)
var moduleOwnerCDHash = regexp.MustCompile(`^[a-f0-9]{40}$`)

func (o *resilienceModuleEnrolledOwner) validMode() bool {
	if o == nil {
		return false
	}
	if o.Mode == "adhoc-exact-fixture" {
		return o.TeamID == "" && o.Identifier == ownerFixtureClientIdentifier && resilienceStackStateHashPattern.MatchString(o.ArtifactSHA256)
	}
	return (o.Mode == "" || o.Mode == "apple-signed") && moduleOwnerTeam.MatchString(o.TeamID)
}
func (o *resilienceModuleEnrolledOwner) verificationKey() (*ecdsa.PublicKey, error) {
	if o == nil || o.UID == 0 || !moduleOwnerIdentifier.MatchString(o.Identifier) || !moduleOwnerCDHash.MatchString(o.CDHash) || len(o.OwnerIntentPublicKeySPKI) > 1024 || !o.validMode() {
		return nil, moduleupdate.ErrDenied
	}
	der, e := base64.StdEncoding.Strict().DecodeString(o.OwnerIntentPublicKeySPKI)
	if e != nil {
		return nil, moduleupdate.ErrDenied
	}
	x, e := x509.ParsePKIXPublicKey(der)
	p, ok := x.(*ecdsa.PublicKey)
	if e != nil || !ok || p.Curve != elliptic.P256() || !p.Curve.IsOnCurve(p.X, p.Y) {
		return nil, moduleupdate.ErrDenied
	}
	return p, nil
}

type resilienceModuleOwnerPolicy struct {
	load func() (resilienceModuleBrokerPolicy, error)
}

func (p resilienceModuleOwnerPolicy) Permit(ctx context.Context, peer moduleupdate.PeerIdentity, i moduleupdate.OwnerInvocation) (moduleupdate.OwnerPolicyBinding, error) {
	denied := moduleupdate.OwnerPolicyBinding{}
	if ctx.Err() != nil || p.load == nil || !peer.Local || !peer.AuditVerified || !peer.CodeVerified || !peer.RestrictedRuntime || peer.AuditSession == "" || peer.ConnectionID == "" || (i.Operation != moduleupdate.OwnerBegin && i.Operation != moduleupdate.OwnerRecover) {
		return denied, moduleupdate.ErrDenied
	}
	policy, e := p.load()
	if e != nil || policy.Owner == nil {
		return denied, moduleupdate.ErrDenied
	}
	if _, e = policy.Owner.verificationKey(); e != nil || peer.UID != policy.Owner.UID || peer.CodeIdentity != policy.Owner.CDHash {
		return denied, moduleupdate.ErrDenied
	}
	m, ok := policy.Manifest.Modules[i.Request.ModuleID]
	if !ok || m.ProtectedOnly {
		return denied, moduleupdate.ErrDenied
	}
	if _, ok = m.Releases[i.Request.ReleaseID]; !ok {
		return denied, moduleupdate.ErrDenied
	}
	return moduleOwnerPolicyBinding(policy)
}

type resilienceModuleOwnerIntent struct{ policy resilienceModuleOwnerPolicy }

func (i resilienceModuleOwnerIntent) VerifyOwnerIntent(ctx context.Context, peer moduleupdate.PeerIdentity, payload, proof []byte) error {
	prefix := []byte("RenCrow-module-update-owner-v1\x00")
	if ctx.Err() != nil || i.policy.load == nil || len(payload) > 8192 || len(proof) == 0 || len(proof) > 128 || !bytes.HasPrefix(payload, prefix) {
		return moduleupdate.ErrDenied
	}
	var c moduleupdate.OwnerChallenge
	if e := json.Unmarshal(payload[len(prefix):], &c); e != nil || !bytes.Equal(payload, c.Bytes()) || !time.Now().Before(c.ExpiresAt) {
		return moduleupdate.ErrDenied
	}
	b, e := i.policy.Permit(ctx, peer, c.Invocation)
	if e != nil || b != c.Policy {
		return moduleupdate.ErrDenied
	}
	peerBytes, e := json.Marshal(peer)
	if e != nil {
		return moduleupdate.ErrDenied
	}
	h := sha256.Sum256(peerBytes)
	if hex.EncodeToString(h[:]) != c.PeerBinding {
		return moduleupdate.ErrDenied
	}
	p, e := i.policy.load()
	if e != nil {
		return moduleupdate.ErrDenied
	}
	binding, e := moduleOwnerPolicyBinding(p)
	if e != nil || binding != b {
		return moduleupdate.ErrDenied
	}
	pub, e := p.Owner.verificationKey()
	if e != nil {
		return moduleupdate.ErrDenied
	}
	digest := sha256.Sum256(payload)
	if !ecdsa.VerifyASN1(pub, digest[:], proof) {
		return moduleupdate.ErrDenied
	}
	return nil
}

var _ moduleupdate.OwnerPolicy = resilienceModuleOwnerPolicy{}
var _ moduleupdate.OwnerIntentVerifier = resilienceModuleOwnerIntent{}
