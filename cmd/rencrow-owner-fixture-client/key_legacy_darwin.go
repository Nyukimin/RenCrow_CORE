//go:build darwin && cgo && !fixturecrypto

package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include "fixture_key_darwin.h"
#include <stdlib.h>
*/
import "C"
import (
	"crypto/sha256"
	"unsafe"
)

type legacyKey struct{ k C.SecKeyRef }

func createFixtureKey(adhoc bool) (fixtureKey, error) {
	if adhoc {
		return nil, denied
	}
	k := C.fixture_generate_ephemeral_key()
	if k == 0 {
		return nil, denied
	}
	return &legacyKey{k}, nil
}
func (k *legacyKey) Close() { C.fixture_release_key(k.k) }
func (k *legacyKey) PublicSPKI() (string, error) {
	var n C.size_t
	r := C.fixture_public_key(k.k, &n)
	if r == nil {
		return "", denied
	}
	defer C.free(unsafe.Pointer(r))
	return publicSPKIBytes(C.GoBytes(unsafe.Pointer(r), C.int(n)))
}
func (k *legacyKey) SignChallenge(b []byte) ([]byte, error) {
	h := sha256.Sum256(b)
	var n C.size_t
	r := C.fixture_sign_digest(k.k, (*C.uchar)(unsafe.Pointer(&h[0])), &n)
	if r == nil || n > 128 {
		return nil, denied
	}
	defer C.free(unsafe.Pointer(r))
	return C.GoBytes(unsafe.Pointer(r), C.int(n)), nil
}
