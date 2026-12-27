package ownerxpc

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"strings"
	"testing"
)

func TestFixtureEnrollmentExactDomain(t *testing.T) {
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	pub, e := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if e != nil {
		t.Fatal(e)
	}
	spki := base64.StdEncoding.EncodeToString(pub)
	nonce, sha, cd := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 40)
	payload, e := FixtureEnrollmentTranscript(nonce, 421, sha, cd, spki)
	if e != nil {
		t.Fatal(e)
	}
	exact := []byte("RenCrow-fixture-enroll-v1\x00" + nonce + "\x00421\x00" + sha + "\x00" + cd + "\x00" + spki)
	if !bytes.Equal(exact, payload) {
		t.Fatal("transcript mismatch")
	}
	digest := sha256.Sum256(payload)
	sig, e := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if e != nil {
		t.Fatal(e)
	}
	proof := base64.StdEncoding.EncodeToString(sig)
	if e = VerifyFixtureEnrollmentProof(nonce, 421, sha, cd, spki, proof); e != nil {
		t.Fatal(e)
	}
	other, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		t.Fatal(e)
	}
	otherPub, e := x509.MarshalPKIXPublicKey(&other.PublicKey)
	if e != nil {
		t.Fatal(e)
	}
	tests := []struct {
		name, nonce, sha, cd, spki, proof string
		pid                               int
	}{
		{"new nonce replay", strings.Repeat("d", 64), sha, cd, spki, proof, 421},
		{"different process", nonce, sha, cd, spki, proof, 422},
		{"different image digest", nonce, strings.Repeat("d", 64), cd, spki, proof, 421},
		{"different code identity", nonce, sha, strings.Repeat("e", 40), spki, proof, 421},
		{"different key", nonce, sha, cd, base64.StdEncoding.EncodeToString(otherPub), proof, 421},
		{"malformed nonce", "a\x00", sha, cd, spki, proof, 421},
		{"invalid PID", nonce, sha, cd, spki, proof, 0},
		{"malformed SHA", nonce, sha + "x", cd, spki, proof, 421},
		{"malformed CDHash", nonce, sha, strings.ToUpper(cd), spki, proof, 421},
		{"malformed public key", nonce, sha, cd, spki + "\n", proof, 421},
		{"trailing signature", nonce, sha, cd, spki, base64.StdEncoding.EncodeToString(append(append([]byte{}, sig...), 0)), 421},
		{"noncanonical proof", nonce, sha, cd, spki, proof + "\n", 421},
	}
	for _, v := range tests {
		t.Run(v.name, func(t *testing.T) {
			if VerifyFixtureEnrollmentProof(v.nonce, v.pid, v.sha, v.cd, v.spki, v.proof) == nil {
				t.Fatal("unexpected admission")
			}
		})
	}
}
