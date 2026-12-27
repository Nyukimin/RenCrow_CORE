package moduleupdate

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func releaseIntakeKey(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	b, e := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if e != nil {
		t.Fatal(e)
	}
	return k, base64.StdEncoding.EncodeToString(b)
}
func signIntake(t *testing.T, k *ecdsa.PrivateKey, raw []byte) string {
	t.Helper()
	h := sha256.Sum256(append([]byte(releaseIntakeDomain), raw...))
	sig, e := ecdsa.SignASN1(rand.Reader, k, h[:])
	if e != nil {
		t.Fatal(e)
	}
	return base64.StdEncoding.EncodeToString(sig)
}
func TestSignedReleaseIntake(t *testing.T) {
	signer, pub := releaseIntakeKey(t)
	owner, ownerPub := releaseIntakeKey(t)
	old := Identity{Version: strings.Repeat("1", 40), Digest: strings.Repeat("2", 64), ExecutableID: "core"}
	m := Manifest{Domain: "local", Modules: map[string]Module{
		"core":           {ID: "core", Services: []string{"core-job"}, Releases: map[string]Release{"core-v1": {ID: "core-v1", Artifacts: map[string]Artifact{"core-job": {ServiceID: "core-job", Identity: old}}}}},
		"resident-model": {ID: "resident-model", ProtectedOnly: true, Services: []string{"model-job"}},
	}, Services: map[string]Service{"core-job": {ID: "core-job", Domain: "system", ModuleID: "core"}, "model-job": {ID: "model-job", Domain: "system", ModuleID: "resident-model"}}}
	p := ReleaseIntakePolicy{Domain: "local", ModuleID: "core", Repository: "example.invalid/core", Services: map[string]ReleaseIntakeService{"core-job": {ExecutableID: "core", GoModule: "example.invalid/core", MainPackage: "example.invalid/core/cmd/core"}}, ReleaseSignerSPKI: pub, OwnerIntentSPKI: ownerPub}
	x := SignedModuleRelease{Schema: SignedReleaseSchema, Domain: "local", ModuleID: "core", Repository: p.Repository, ReleaseID: "core-v2", SourceRevision: strings.Repeat("3", 40), Sequence: 1, PreviousDigest: emptyReleaseDigest, Artifacts: map[string]ArtifactRecord{"core-job": {Component: "core", SourceRevision: strings.Repeat("3", 40), BuildID: "fixture-build", Module: "example.invalid/core", MainPackage: "example.invalid/core/cmd/core", GOOS: runtime.GOOS, GOARCH: runtime.GOARCH, ExecutableID: "core", SHA256: strings.Repeat("4", 64), Size: 100}}}
	encode := func(v SignedModuleRelease) []byte {
		b, e := json.Marshal(v)
		if e != nil {
			t.Fatal(e)
		}
		return b
	}
	copyRelease := func(v SignedModuleRelease) SignedModuleRelease {
		var out SignedModuleRelease
		if e := json.Unmarshal(encode(v), &out); e != nil {
			t.Fatal(e)
		}
		return out
	}
	raw := encode(x)
	sig := signIntake(t, signer, raw)
	initial := ReleaseIntakeState{}
	got, e := VerifySignedReleaseIntake(p, m, initial, raw, sig)
	if e != nil || got.Replay || got.Record.ReleaseID != x.ReleaseID || len(m.Modules["core"].Releases) != 1 {
		t.Fatal("pure first admission failed", e)
	}
	state := ReleaseIntakeState{Sequence: 1, LastDigest: got.Digest, Known: map[string]string{x.ReleaseID: got.Digest}}
	replay, e := VerifySignedReleaseIntake(p, m, state, raw, sig)
	if e != nil || !replay.Replay {
		t.Fatal("idempotent exact last replay failed", e)
	}
	next := copyRelease(x)
	next.Sequence = 2
	next.PreviousDigest = got.Digest
	next.ReleaseID = "core-v3"
	nraw := encode(next)
	if a, e := VerifySignedReleaseIntake(p, m, state, nraw, signIntake(t, signer, nraw)); e != nil || a.Replay {
		t.Fatal("valid chained next release rejected", e)
	}
	if _, e = VerifySignedReleaseIntake(p, m, initial, raw, signIntake(t, owner, raw)); e == nil {
		t.Fatal("owner intent key admitted release")
	}
	sameKey := p
	sameKey.OwnerIntentSPKI = pub
	if _, e = VerifySignedReleaseIntake(sameKey, m, initial, raw, sig); e == nil {
		t.Fatal("separate approval roles not enforced")
	}
	tests := []struct {
		name   string
		change func(*SignedModuleRelease)
	}{
		{"foreign module", func(y *SignedModuleRelease) { y.ModuleID = "resident-model" }},
		{"foreign repository", func(y *SignedModuleRelease) { y.Repository = "other.invalid/repo" }},
		{"wrong namespace", func(y *SignedModuleRelease) { y.Domain = "foreign" }},
		{"missing artifact", func(y *SignedModuleRelease) { delete(y.Artifacts, "core-job") }},
		{"arbitrary extra service", func(y *SignedModuleRelease) { y.Artifacts["model-job"] = y.Artifacts["core-job"] }},
		{"wrong sequence", func(y *SignedModuleRelease) { y.Sequence = 2 }},
		{"wrong predecessor", func(y *SignedModuleRelease) { y.PreviousDigest = strings.Repeat("a", 64) }},
		{"existing release overwrite", func(y *SignedModuleRelease) { y.ReleaseID = "core-v1" }},
		{"wrong source revision", func(y *SignedModuleRelease) { y.SourceRevision = strings.Repeat("a", 40) }},
		{"modified source", func(y *SignedModuleRelease) {
			a := y.Artifacts["core-job"]
			a.SourceModified = true
			y.Artifacts["core-job"] = a
		}},
		{"wrong executable", func(y *SignedModuleRelease) {
			a := y.Artifacts["core-job"]
			a.ExecutableID = "other"
			y.Artifacts["core-job"] = a
		}},
		{"wrong package", func(y *SignedModuleRelease) {
			a := y.Artifacts["core-job"]
			a.MainPackage = "example.invalid/other"
			y.Artifacts["core-job"] = a
		}},
		{"wrong platform", func(y *SignedModuleRelease) {
			a := y.Artifacts["core-job"]
			a.GOARCH = "other"
			y.Artifacts["core-job"] = a
		}},
		{"oversized binary", func(y *SignedModuleRelease) {
			a := y.Artifacts["core-job"]
			a.Size = 513 << 20
			y.Artifacts["core-job"] = a
		}},
		{"bad digest", func(y *SignedModuleRelease) {
			a := y.Artifacts["core-job"]
			a.SHA256 = "not-a-digest"
			y.Artifacts["core-job"] = a
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			y := copyRelease(x)
			tt.change(&y)
			b := encode(y)
			if _, e := VerifySignedReleaseIntake(p, m, initial, b, signIntake(t, signer, b)); e == nil {
				t.Fatal("unapproved release admitted")
			}
		})
	}
	for _, b := range [][]byte{append(append([]byte{}, raw...), '\n'), append([]byte(`{"Schema":"bad",`), raw[1:]...), append([]byte(`{"Path":"/tmp/unapproved",`), raw[1:]...)} {
		if _, e = VerifySignedReleaseIntake(p, m, initial, b, signIntake(t, signer, b)); e == nil {
			t.Fatal("noncanonical/extra fields admitted")
		}
	}
	altered := copyRelease(x)
	a := altered.Artifacts["core-job"]
	a.SHA256 = strings.Repeat("5", 64)
	altered.Artifacts["core-job"] = a
	b := encode(altered)
	if _, e = VerifySignedReleaseIntake(p, m, state, b, signIntake(t, signer, b)); e == nil {
		t.Fatal("existing sequence mutation admitted")
	}
	if _, e = VerifySignedReleaseIntake(p, m, initial, b, sig); e == nil {
		t.Fatal("artifact digest not covered by signature")
	}
	next.ReleaseID = x.ReleaseID
	b = encode(next)
	if _, e = VerifySignedReleaseIntake(p, m, state, b, signIntake(t, signer, b)); e == nil {
		t.Fatal("existing release history reused")
	}
	uncertain := ReleaseIntakeState{Sequence: 1, LastDigest: got.Digest}
	if _, e = VerifySignedReleaseIntake(p, m, uncertain, raw, sig); e == nil {
		t.Fatal("unknown state admitted")
	}
}
