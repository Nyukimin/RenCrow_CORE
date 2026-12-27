//go:build darwin && cgo && fixturecrypto

package main

/*
#include <stdlib.h>
void *fixture_swift_key_create(void);
void fixture_swift_key_release(void *);
unsigned char *fixture_swift_public(void *,size_t *);
unsigned char *fixture_swift_sign_challenge(void *,const unsigned char *,size_t,size_t *);
*/
import "C"
import "unsafe"

type swiftKey struct{ p unsafe.Pointer }

func createFixtureKey(adhoc bool) (fixtureKey, error) {
	p := C.fixture_swift_key_create()
	if p == nil {
		return nil, denied
	}
	return &swiftKey{p}, nil
}
func (k *swiftKey) Close() { C.fixture_swift_key_release(k.p); k.p = nil }
func (k *swiftKey) PublicSPKI() (string, error) {
	var n C.size_t
	r := C.fixture_swift_public(k.p, &n)
	if r == nil {
		return "", denied
	}
	defer C.free(unsafe.Pointer(r))
	if n != 65 {
		return "", denied
	}
	return publicSPKIBytes(C.GoBytes(unsafe.Pointer(r), C.int(n)))
}
func (k *swiftKey) SignChallenge(b []byte) ([]byte, error) {
	if len(b) == 0 || len(b) > 4096 {
		return nil, denied
	}
	var n C.size_t
	r := C.fixture_swift_sign_challenge(k.p, (*C.uchar)(unsafe.Pointer(&b[0])), C.size_t(len(b)), &n)
	if r == nil {
		return nil, denied
	}
	defer C.free(unsafe.Pointer(r))
	if n == 0 || n > 128 {
		return nil, denied
	}
	return C.GoBytes(unsafe.Pointer(r), C.int(n)), nil
}
