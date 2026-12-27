//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include "fixture_key_darwin.h"
#include <libproc.h>
#include <stdlib.h>
*/
import "C"
import (
	"encoding/base64"
	"encoding/json"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate/ownerxpc"
	"golang.org/x/sys/unix"
	"os"
	"regexp"
	"strings"
	"time"
	"unsafe"
)

const installedFixtureClient = "/Library/Application Support/RenCrow/owner-module-update-fixture/client"

var rootInstallerPath = regexp.MustCompile(`^/Library/Application Support/RenCrow/owner-fixture-install-once-[A-Za-z0-9_-]{1,90}/installer$`)
var enrollmentNonce = regexp.MustCompile(`^[a-f0-9]{64}$`)

type rootParentWitness struct {
	PID                 int
	Path, SHA, Identity string
	Sec, Usec           uint64
}

func privateRootPipe(s unix.Stat_t) bool {
	return s.Mode&unix.S_IFMT == unix.S_IFIFO && s.Nlink == 0 && s.Uid == 0
}
func rootEnrollmentPipes() bool {
	var a, b unix.Stat_t
	return unix.Fstat(0, &a) == nil && unix.Fstat(1, &b) == nil && privateRootPipe(a) && privateRootPipe(b) && (a.Dev != b.Dev || a.Ino != b.Ino)
}
func rootParent() (rootParentWitness, error) {
	var buf [C.PROC_PIDPATHINFO_MAXSIZE]C.char
	var sec, usec C.uint64_t
	p := int(C.fixture_root_parent(&buf[0], C.size_t(len(buf)), &sec, &usec))
	path := C.GoString(&buf[0])
	if p <= 1 || p != os.Getppid() || !rootInstallerPath.MatchString(path) {
		return rootParentWitness{}, denied
	}
	var id string
	sha, e := digestFile(path, true, &id)
	if e != nil {
		return rootParentWitness{}, denied
	}
	pathC := C.CString(path)
	defer C.free(unsafe.Pointer(pathC))
	if C.fixture_check_installer_image(pathC) != 1 {
		return rootParentWitness{}, denied
	}
	var id2 string
	sha2, e := digestFile(path, true, &id2)
	if e != nil || sha2 != sha || id2 != id || os.Getppid() != p {
		return rootParentWitness{}, denied
	}
	var sec2, usec2 C.uint64_t
	if int(C.fixture_root_parent(&buf[0], C.size_t(len(buf)), &sec2, &usec2)) != p || C.GoString(&buf[0]) != path || sec != sec2 || usec != usec2 {
		return rootParentWitness{}, denied
	}
	return rootParentWitness{PID: p, Path: path, SHA: sha, Identity: id, Sec: uint64(sec), Usec: uint64(usec)}, nil
}
func rootEnrollmentPreflight(self selfIdentity) (rootParentWitness, error) {
	if os.Geteuid() != 501 || self.UID != 501 || self.Mode != "adhoc-exact-fixture" || !rootEnrollmentPipes() {
		return rootParentWitness{}, denied
	}
	path, e := os.Executable()
	if e != nil || path != installedFixtureClient {
		return rootParentWitness{}, denied
	}
	var image string
	sha, e := digestFile(installedFixtureClient, true, &image)
	if e != nil || sha != self.SHA256 || image != self.imageIdentity {
		return rootParentWitness{}, denied
	}
	return rootParent()
}

type enrollmentProof struct {
	PID   int
	Proof string
}
type enrollmentOnce struct {
	used     bool
	deadline time.Time
}

func (s *enrollmentOnce) accept(line string, pid int, self selfIdentity, spki string, sign func([]byte) ([]byte, error), now func() time.Time) (enrollmentProof, error) {
	if s.used || !now().Before(s.deadline) || sign == nil {
		return enrollmentProof{}, denied
	}
	s.used = true
	nonce := strings.TrimPrefix(line, "enroll-fixture ")
	if line == nonce || !enrollmentNonce.MatchString(nonce) {
		return enrollmentProof{}, denied
	}
	transcript, e := ownerxpc.FixtureEnrollmentTranscript(nonce, pid, self.SHA256, self.CDHash, spki)
	if e != nil {
		return enrollmentProof{}, denied
	}
	sig, e := sign(transcript)
	if e != nil || len(sig) == 0 || len(sig) > 128 || !now().Before(s.deadline) {
		return enrollmentProof{}, denied
	}
	return enrollmentProof{PID: pid, Proof: base64.StdEncoding.EncodeToString(sig)}, nil
}
func runRootEnrollment(input <-chan string, self selfIdentity, spki string, key fixtureKey, parent rootParentWitness) error {
	s := enrollmentOnce{deadline: time.Now().Add(30 * time.Second)}
	select {
	case line, ok := <-input:
		if !ok {
			return denied
		}
		checked, e := rootEnrollmentPreflight(self)
		if e != nil || checked != parent {
			return denied
		}
		proof, e := s.accept(line, os.Getpid(), self, spki, key.SignChallenge, time.Now)
		if e != nil {
			return denied
		}
		checked, e = rootEnrollmentPreflight(self)
		if e != nil || checked != parent || !time.Now().Before(s.deadline) {
			return denied
		}
		if json.NewEncoder(os.Stdout).Encode(proof) != nil {
			return denied
		}
		return nil
	case <-time.After(time.Until(s.deadline)):
		return denied
	}
}
