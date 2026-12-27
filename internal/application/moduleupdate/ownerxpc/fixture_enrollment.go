package ownerxpc

// The one-use enrollment transcript below is only for the fixed temporary
// acceptance fixture. It is NOT an owner key enrollment API for production.
// The caller must independently establish root authorization, the exact
// root-owned executable and runtime process witness, a private inherited
// connection, and an unconsumed root-generated nonce. Cryptographic proof
// alone cannot establish those OS properties.

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"regexp"
	"strconv"
)

const FixtureEnrollmentDomain = "RenCrow-fixture-enroll-v1\x00"

var fixtureEnrollmentHex64 = regexp.MustCompile(`^[a-f0-9]{64}$`)
var fixtureEnrollmentHex40 = regexp.MustCompile(`^[a-f0-9]{40}$`)
var errFixtureEnrollment = errors.New("fixture enrollment denied")

func fixtureEnrollmentPublicKey(spki string) (*ecdsa.PublicKey, error) {
	if len(spki) == 0 || len(spki) > 1024 {
		return nil, errFixtureEnrollment
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(spki)
	if err != nil || base64.StdEncoding.EncodeToString(raw) != spki {
		return nil, errFixtureEnrollment
	}
	parsed, err := x509.ParsePKIXPublicKey(raw)
	p, ok := parsed.(*ecdsa.PublicKey)
	if err != nil || !ok || p.Curve != elliptic.P256() || !p.Curve.IsOnCurve(p.X, p.Y) {
		return nil, errFixtureEnrollment
	}
	canonical, err := x509.MarshalPKIXPublicKey(p)
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, errFixtureEnrollment
	}
	return p, nil
}

// FixtureEnrollmentTranscript is a domain-separated deterministic proof
// format, binding the new fixture key to the root-generated nonce, exact
// runtime PID, image digest, code-signing hash, and canonical public key.
func FixtureEnrollmentTranscript(nonce string, pid int, artifactSHA, cdhash, spki string) ([]byte, error) {
	if !fixtureEnrollmentHex64.MatchString(nonce) || pid <= 0 || int64(pid) > 2147483647 || !fixtureEnrollmentHex64.MatchString(artifactSHA) || !fixtureEnrollmentHex40.MatchString(cdhash) {
		return nil, errFixtureEnrollment
	}
	if _, err := fixtureEnrollmentPublicKey(spki); err != nil {
		return nil, err
	}
	return []byte(FixtureEnrollmentDomain + nonce + "\x00" + strconv.Itoa(pid) + "\x00" + artifactSHA + "\x00" + cdhash + "\x00" + spki), nil
}

// VerifyFixtureEnrollmentProof validates exactly the supplied canonical
// transcript. The root installer must compare claimed PID and code identity
// against its separately observed child process and consume the nonce once.
func VerifyFixtureEnrollmentProof(nonce string, pid int, artifactSHA, cdhash, spki, proof string) error {
	payload, err := FixtureEnrollmentTranscript(nonce, pid, artifactSHA, cdhash, spki)
	if err != nil {
		return err
	}
	if len(proof) == 0 || len(proof) > 172 {
		return errFixtureEnrollment
	}
	signature, err := base64.StdEncoding.Strict().DecodeString(proof)
	if err != nil || base64.StdEncoding.EncodeToString(signature) != proof || len(signature) > 128 {
		return errFixtureEnrollment
	}
	p, err := fixtureEnrollmentPublicKey(spki)
	if err != nil {
		return err
	}
	h := sha256.Sum256(payload)
	if !ecdsa.VerifyASN1(p, h[:], signature) {
		return errFixtureEnrollment
	}
	return nil
}
