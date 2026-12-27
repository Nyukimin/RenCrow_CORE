//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include "fixture_key_darwin.h"
#include <stdlib.h>
*/
import "C"
import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate/ownerxpc"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"strings"
	"time"
	"unsafe"
)

const fixtureID = "com.rencrow.owner-module-update.fixture.client"
const pinPath = "/Library/Application Support/RenCrow/owner-module-update-fixture/client-pin.json"

var denied = errors.New("fixture identity, key or authorization unavailable")

type selfIdentity struct {
	Identifier, Team, CDHash string
	UID                      uint32
}
type pinFile struct {
	Self                  selfIdentity
	OwnerPublicSPKI       string
	OwnerPublicSPKISHA256 string
	Pin                   ownerxpc.OwnerClientPin
}

func invocation(op moduleupdate.OwnerOperation, restore bool) moduleupdate.OwnerInvocation {
	if restore {
		return moduleupdate.OwnerInvocation{Operation: op, Request: moduleupdate.Request{OperationID: "fixture-restore", ModuleID: "fixture", ReleaseID: "fixture-v1"}}
	}
	return moduleupdate.OwnerInvocation{Operation: op, Request: moduleupdate.Request{OperationID: "fixture-first-acceptance", ModuleID: "fixture", ReleaseID: "fixture-v2"}}
}
func failureInvocation(op moduleupdate.OwnerOperation) moduleupdate.OwnerInvocation {
	return moduleupdate.OwnerInvocation{Operation: op, Request: moduleupdate.Request{OperationID: "fixture-failure-acceptance", ModuleID: "fixture", ReleaseID: "fixture-v2"}}
}
func actualSelf() (selfIdentity, error) {
	var team [11]C.char
	var hash [41]C.char
	if C.fixture_check_self(&team[0], &hash[0]) != 1 {
		return selfIdentity{}, denied
	}
	return selfIdentity{Identifier: fixtureID, Team: C.GoString(&team[0]), CDHash: C.GoString(&hash[0]), UID: uint32(os.Geteuid())}, nil
}

// Root-owned descriptor walk, no group/other-writable ancestor, no symlink.
// ACLs are checked by native helper; no user-supplied path can be loaded.
func readPin() (pinFile, error) {
	var p pinFile
	fd, e := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if e != nil {
		return p, denied
	}
	defer func() {
		if fd >= 0 {
			unix.Close(fd)
		}
	}()
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 || C.fixture_no_acl(C.int(fd)) != 1 {
		return p, denied
	}
	parts := strings.Split(strings.TrimPrefix(pinPath, "/"), "/")
	for n, part := range parts {
		flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW
		if n < len(parts)-1 {
			flags |= unix.O_DIRECTORY
		}
		next, e := unix.Openat(fd, part, flags, 0)
		if e != nil {
			return p, denied
		}
		unix.Close(fd)
		fd = next
		if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&0022 != 0 || C.fixture_no_acl(C.int(fd)) != 1 {
			return p, denied
		}
		if n == len(parts)-1 && (st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Size < 1 || st.Size > 8192) {
			return p, denied
		}
	}
	f := os.NewFile(uintptr(fd), pinPath)
	fd = -1
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 8193))
	if e != nil || len(b) > 8192 {
		return p, denied
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil {
		return pinFile{}, denied
	}
	var tail any
	if d.Decode(&tail) != io.EOF {
		return pinFile{}, denied
	}
	// Canonical bytes (same encoding as installer) reject duplicate keys.
	canonical, e := json.Marshal(p)
	if e != nil || string(b) != string(canonical) {
		return pinFile{}, denied
	}
	return p, nil
}

type fixturePin struct {
	self selfIdentity
	spki string
}

func (v fixturePin) VerifyClientPin(ctx context.Context) (ownerxpc.OwnerClientPin, error) {
	if ctx.Err() != nil {
		return ownerxpc.OwnerClientPin{}, denied
	}
	s, e := actualSelf()
	if e != nil || s != v.self {
		return ownerxpc.OwnerClientPin{}, denied
	}
	p, e := readPin()
	if e != nil || p.Self != s || p.OwnerPublicSPKI != v.spki || p.OwnerPublicSPKISHA256 != spkiFingerprint(v.spki) || p.Pin.OwnerUID != s.UID || p.Pin.OwnerCDHash != s.CDHash || p.Pin.BrokerIdentifier != "com.rencrow.owner-module-update.fixture.broker" {
		return ownerxpc.OwnerClientPin{}, denied
	}
	return p.Pin, nil
}

type fixtureSigner struct {
	key      C.SecKeyRef
	approved moduleupdate.OwnerInvocation
	used     bool
}

func (s *fixtureSigner) SignApprovedOwnerUpdate(ctx context.Context, i moduleupdate.OwnerInvocation, c moduleupdate.OwnerChallenge) ([]byte, error) {
	if s.used || ctx.Err() != nil || i != s.approved || c.Invocation != i || !time.Now().Before(c.ExpiresAt) {
		return nil, denied
	}
	s.used = true
	digest := sha256.Sum256(c.Bytes())
	var n C.size_t
	result := C.fixture_sign_digest(s.key, (*C.uchar)(unsafe.Pointer(&digest[0])), &n)
	if result == nil {
		return nil, denied
	}
	defer C.free(unsafe.Pointer(result))
	if n == 0 || n > 128 {
		return nil, denied
	}
	return C.GoBytes(unsafe.Pointer(result), C.int(n)), nil
}
func publicSPKI(key C.SecKeyRef) (string, error) {
	var n C.size_t
	r := C.fixture_public_key(key, &n)
	if r == nil {
		return "", denied
	}
	defer C.free(unsafe.Pointer(r))
	if n != 65 {
		return "", denied
	}
	x, y := elliptic.Unmarshal(elliptic.P256(), C.GoBytes(unsafe.Pointer(r), C.int(n)))
	if x == nil {
		return "", denied
	}
	b, e := x509.MarshalPKIXPublicKey(&ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y})
	if e != nil {
		return "", denied
	}
	return base64.StdEncoding.EncodeToString(b), nil
}
func spkiFingerprint(spki string) string {
	b, e := base64.StdEncoding.Strict().DecodeString(spki)
	if e != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func runMain() int {
	if len(os.Args) != 2 || os.Args[1] != "--prepare-explicit-fixture" || os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "fixture only: explicit approval required")
		return 2
	}
	self, e := actualSelf()
	if e != nil || self.UID == 0 {
		fmt.Fprintln(os.Stderr, denied)
		return 1
	}
	key := C.fixture_generate_ephemeral_key()
	if key == 0 {
		fmt.Fprintln(os.Stderr, "nonpermanent Secure Enclave key unavailable; no fallback")
		return 1
	}
	defer C.fixture_release_key(key)
	spki, e := publicSPKI(key)
	if e != nil {
		fmt.Fprintln(os.Stderr, denied)
		return 1
	}
	if json.NewEncoder(os.Stdout).Encode(struct {
		Self                  selfIdentity
		OwnerPublicSPKI       string
		OwnerPublicSPKISHA256 string
	}{self, spki, spkiFingerprint(spki)}) != nil {
		return 1
	}
	// One live process retains only an opaque nonexportable key. Bound the
	// initial enrollment and operator commands; EOF/timeout never signs.
	input := make(chan string)
	go func() {
		defer close(input)
		scanner := bufio.NewScanner(os.Stdin)
		scanner.Buffer(make([]byte, 128), 256)
		for scanner.Scan() {
			input <- scanner.Text()
		}
	}()
	next := func(want string) bool {
		select {
		case s, ok := <-input:
			return ok && s == want
		case <-time.After(5 * time.Minute):
			return false
		}
	}
	if !next("continue-fixture") {
		return 1
	}
	v := fixturePin{self: self, spki: spki}
	run := func(i moduleupdate.OwnerInvocation) (moduleupdate.Phase, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		s := &fixtureSigner{key: key, approved: i}
		client, e := ownerxpc.OpenInstalledOwnerFixtureClient(ctx, v, s)
		if e != nil {
			return "", e
		}
		defer client.Close()
		r, e := client.RunApproved(ctx, i)
		if e != nil {
			return "", e
		}
		fmt.Printf("fixture receipt: %s %s\n", r.OperationID, r.Phase)
		return r.Phase, nil
	}
	phase, e := run(invocation(moduleupdate.OwnerBegin, false))
	if e != nil {
		fmt.Fprintln(os.Stderr, "fixture outcome unconfirmed; no replay; explicit same-operation recovery only")
		if !next("recover-fixture") {
			return 1
		}
		phase, e = run(invocation(moduleupdate.OwnerRecover, false))
	}
	if e != nil || phase != moduleupdate.Committed {
		return 1
	}
	if !next("restore-fixture") {
		fmt.Fprintln(os.Stderr, "fixture forward committed; restoration not verified")
		return 3
	}
	phase, e = run(invocation(moduleupdate.OwnerBegin, true))
	if e != nil {
		fmt.Fprintln(os.Stderr, "fixture restore unknown; explicit same-operation recovery only")
		if !next("recover-restore-fixture") {
			return 1
		}
		phase, e = run(invocation(moduleupdate.OwnerRecover, true))
	}
	if e != nil || phase != moduleupdate.Committed {
		return 1
	}
	// Deliberate fixture-only failure test is separately explicit, after v1
	// restoration. Expected terminal outcome is RolledBack, never committed.
	if !next("failure-fixture") {
		return 0
	}
	phase, e = run(failureInvocation(moduleupdate.OwnerBegin))
	if e != nil {
		fmt.Fprintln(os.Stderr, "fixture deliberate failure outcome unknown; explicit same-operation recovery only")
		if !next("recover-failure-fixture") {
			return 1
		}
		phase, e = run(failureInvocation(moduleupdate.OwnerRecover))
	}
	if e != nil || phase != moduleupdate.RolledBack {
		return 1
	}
	return 0
}
func main() { os.Exit(runMain()) }
