package moduleupdate

// Signed release intake is a pure admission contract for a future separately
// installed release importer. It does not write catalog state, open paths,
// execute commands, grant owner intent, or modify a service. Production must
// bind this to a root-protected CAS journal and independent byte/build stamp
// verification before publishing any release into ProtectedCatalog.

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"runtime"
)

const SignedReleaseSchema = "rencrow.signed-module-release/v1"
const releaseIntakeDomain = "RenCrow-signed-release-v1\x00"
const emptyReleaseDigest = "0000000000000000000000000000000000000000000000000000000000000000"

type ReleaseIntakeService struct {
	ExecutableID, GoModule, MainPackage string
}

// All policy fields are independently enrolled in root-owned storage.
// ReleaseSignerSPKI is a separate trusted build/release approval key.
// OwnerIntentSPKI is the standing owner-operation signing authority, never a
// substitute for release approval. New production modules are not admitted
// by a signed release document.
type ReleaseIntakePolicy struct {
	Domain, ModuleID, Repository       string
	Services                           map[string]ReleaseIntakeService
	ReleaseSignerSPKI, OwnerIntentSPKI string
}

// A release contains data/identity only: no filesystem path, command,
// environment, privileges or launchd labels. Artifact bytes and actual Go
// build metadata must be independently verified before root publication.
type SignedModuleRelease struct {
	Schema, Domain, ModuleID, Repository, ReleaseID, SourceRevision string
	Sequence                                                        uint64
	PreviousDigest                                                  string
	Artifacts                                                       map[string]ArtifactRecord
}

type ReleaseIntakeState struct {
	Sequence   uint64
	LastDigest string
	// Known is the protected accepted release ID → canonical signed payload
	// digest set, not a client-supplied history.
	Known map[string]string
}
type VerifiedReleaseIntake struct {
	Record SignedModuleRelease
	Digest string
	// A retransmission of the last already accepted exact record is a no-op.
	Replay bool
}

var releaseRepoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{2,254}$`)

func releasePublicKey(s string) (*ecdsa.PublicKey, error) {
	if len(s) == 0 || len(s) > 1024 {
		return nil, ErrDenied
	}
	raw, e := base64.StdEncoding.Strict().DecodeString(s)
	if e != nil || base64.StdEncoding.EncodeToString(raw) != s {
		return nil, ErrDenied
	}
	k, e := x509.ParsePKIXPublicKey(raw)
	p, ok := k.(*ecdsa.PublicKey)
	if e != nil || !ok || p.Curve != elliptic.P256() || !p.Curve.IsOnCurve(p.X, p.Y) {
		return nil, ErrDenied
	}
	canon, e := x509.MarshalPKIXPublicKey(p)
	if e != nil || !bytes.Equal(canon, raw) {
		return nil, ErrDenied
	}
	return p, nil
}
func releaseIntakePolicyValid(p ReleaseIntakePolicy, m Manifest) bool {
	mod, ok := m.Modules[p.ModuleID]
	if m.validate() != nil || !ok || mod.ProtectedOnly || p.Domain != m.Domain || !idPattern.MatchString(p.ModuleID) || !releaseRepoPattern.MatchString(p.Repository) || len(p.Services) != len(mod.Services) || p.ReleaseSignerSPKI == p.OwnerIntentSPKI {
		return false
	}
	if _, e := releasePublicKey(p.ReleaseSignerSPKI); e != nil {
		return false
	}
	if _, e := releasePublicKey(p.OwnerIntentSPKI); e != nil {
		return false
	}
	for _, sid := range mod.Services {
		v, ok := p.Services[sid]
		if !ok || !idPattern.MatchString(v.ExecutableID) || v.GoModule == "" || v.MainPackage == "" || len(v.GoModule) > 256 || len(v.MainPackage) > 256 {
			return false
		}
	}
	return true
}
func releaseStateValid(st ReleaseIntakeState) bool {
	if st.Sequence == 0 {
		return (st.LastDigest == "" || st.LastDigest == emptyReleaseDigest) && len(st.Known) == 0
	}
	if !digestPattern.MatchString(st.LastDigest) || uint64(len(st.Known)) != st.Sequence {
		return false
	}
	found := false
	for rid, d := range st.Known {
		if !idPattern.MatchString(rid) || !digestPattern.MatchString(d) {
			return false
		}
		if d == st.LastDigest {
			found = true
		}
	}
	return found
}

func verifyReleaseIntakeArtifacts(x SignedModuleRelease, p ReleaseIntakePolicy) bool {
	if !revisionPattern.MatchString(x.SourceRevision) || len(x.Artifacts) != len(p.Services) {
		return false
	}
	for sid, spec := range p.Services {
		a, ok := x.Artifacts[sid]
		if !ok || a.Component != p.ModuleID || a.SourceRevision != x.SourceRevision || a.ExecutableID != spec.ExecutableID || a.Module != spec.GoModule || a.MainPackage != spec.MainPackage || a.GOOS != runtime.GOOS || a.GOARCH != runtime.GOARCH || a.SourceModified || a.Size <= 0 || a.Size > 512<<20 || a.BuildID == "" || len(a.BuildID) > 1024 || !digestPattern.MatchString(a.SHA256) {
			return false
		}
	}
	return true
}

// VerifySignedReleaseIntake is intentionally read-only. Caller must validate
// the protected manifest/state/authorization lock, verify actual root-owned
// artifact bytes+build stamps and atomically advance the intake journal
// before publication. Verifying a new approved release is not permission to
// update it; the independent owner-intent/controller retains that authority.
func VerifySignedReleaseIntake(p ReleaseIntakePolicy, m Manifest, st ReleaseIntakeState, raw []byte, signature string) (VerifiedReleaseIntake, error) {
	zero := VerifiedReleaseIntake{}
	if !releaseIntakePolicyValid(p, m) || !releaseStateValid(st) || len(raw) == 0 || len(raw) > 1<<20 || len(signature) == 0 || len(signature) > 172 {
		return zero, ErrDenied
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var x SignedModuleRelease
	if dec.Decode(&x) != nil || dec.Decode(new(any)) != io.EOF {
		return zero, ErrDenied
	}
	canonical, e := json.Marshal(x)
	if e != nil || !bytes.Equal(raw, canonical) || x.Schema != SignedReleaseSchema || x.Domain != p.Domain || x.ModuleID != p.ModuleID || x.Repository != p.Repository || !idPattern.MatchString(x.ReleaseID) || x.Sequence == 0 || !digestPattern.MatchString(x.PreviousDigest) || !verifyReleaseIntakeArtifacts(x, p) {
		return zero, ErrDenied
	}
	sig, e := base64.StdEncoding.Strict().DecodeString(signature)
	if e != nil || base64.StdEncoding.EncodeToString(sig) != signature || len(sig) > 128 {
		return zero, ErrDenied
	}
	key, e := releasePublicKey(p.ReleaseSignerSPKI)
	if e != nil {
		return zero, ErrDenied
	}
	h := sha256.Sum256(append([]byte(releaseIntakeDomain), raw...))
	if !ecdsa.VerifyASN1(key, h[:], sig) {
		return zero, ErrDenied
	}
	digestBytes := sha256.Sum256(raw)
	digest := hex.EncodeToString(digestBytes[:])
	if st.Sequence > 0 && x.Sequence == st.Sequence && digest == st.LastDigest && st.Known[x.ReleaseID] == digest {
		return VerifiedReleaseIntake{Record: x, Digest: digest, Replay: true}, nil
	}
	// New releases must extend the exact root protected accepted history.
	// An earlier/altered release ID or forked sequence is denied.
	if st.Sequence == ^uint64(0) || x.Sequence != st.Sequence+1 {
		return zero, ErrDenied
	}
	pred := st.LastDigest
	if st.Sequence == 0 {
		pred = emptyReleaseDigest
	}
	if x.PreviousDigest != pred || st.Known[x.ReleaseID] != "" {
		return zero, ErrDenied
	}
	// Don't allow replacing a release already present in the root-owned manifest.
	if _, exists := m.Modules[p.ModuleID].Releases[x.ReleaseID]; exists {
		return zero, ErrDenied
	}
	return VerifiedReleaseIntake{Record: x, Digest: digest}, nil
}
