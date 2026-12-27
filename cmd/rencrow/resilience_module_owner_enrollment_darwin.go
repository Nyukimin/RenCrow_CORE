//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>
#include <CoreFoundation/CoreFoundation.h>
#include <sys/acl.h>
#include <sys/stat.h>
#include <string.h>
#include <stdlib.h>
#include <errno.h>
static int module_no_acl(int fd){
    struct stat first,last;
    if(fstat(fd,&first)!=0)return 0;
    errno=0;acl_t a=acl_get_fd_np(fd,ACL_TYPE_EXTENDED);
    if(!a){int saved=errno;if(saved!=ENOENT||fstat(fd,&last)!=0)return 0;return first.st_dev==last.st_dev&&first.st_ino==last.st_ino;}
    if(acl_valid(a)!=0){acl_free(a);return 0;}
    acl_entry_t entry;errno=0;int result=acl_get_entry(a,ACL_FIRST_ENTRY,&entry),saved=errno;acl_free(a);
    return result==-1&&saved==EINVAL;
}
static int module_equal_string(CFTypeRef x,const char *s){
    if(!x||CFGetTypeID(x)!=CFStringGetTypeID())return 0;
    CFStringRef v=CFStringCreateWithCString(kCFAllocatorDefault,s,kCFStringEncodingUTF8);if(!v)return 0;
    int ok=CFEqual(x,v);CFRelease(v);return ok;
}
static int module_check_static_owner(const char *path,const char *req,const char *ident,const char *team,const unsigned char *cdhash,int adhoc){
    CFURLRef url=CFURLCreateFromFileSystemRepresentation(kCFAllocatorDefault,(const UInt8*)path,strlen(path),false);
    CFStringRef requirement=CFStringCreateWithCString(kCFAllocatorDefault,req,kCFStringEncodingUTF8);
    SecStaticCodeRef code=NULL;SecRequirementRef rule=NULL;CFDictionaryRef info=NULL;int ok=0;
    if(!url||!requirement)goto end;
    if(SecStaticCodeCreateWithPath(url,kSecCSDefaultFlags,&code)!=errSecSuccess||SecRequirementCreateWithString(requirement,kSecCSDefaultFlags,&rule)!=errSecSuccess)goto end;
    if(SecStaticCodeCheckValidity(code,kSecCSStrictValidate|kSecCSCheckAllArchitectures,rule)!=errSecSuccess)goto end;
    if(SecCodeCopySigningInformation((SecCodeRef)code,kSecCSSigningInformation,&info)!=errSecSuccess||!info)goto end;
    CFTypeRef flags=CFDictionaryGetValue(info,kSecCodeInfoFlags);int64_t fl=0;
    if(!flags||CFGetTypeID(flags)!=CFNumberGetTypeID()||!CFNumberGetValue(flags,kCFNumberSInt64Type,&fl)||!(fl&kSecCodeSignatureRuntime))goto end;
    if(!module_equal_string(CFDictionaryGetValue(info,kSecCodeInfoIdentifier),ident))goto end;
    CFTypeRef actualTeam=CFDictionaryGetValue(info,kSecCodeInfoTeamIdentifier);
    if(adhoc){if(!(fl&kSecCodeSignatureAdhoc)||(actualTeam&&(CFGetTypeID(actualTeam)!=CFStringGetTypeID()||CFStringGetLength((CFStringRef)actualTeam)>0)))goto end;}
    else if(!module_equal_string(actualTeam,team))goto end;
    CFTypeRef unique=CFDictionaryGetValue(info,kSecCodeInfoUnique);
    if(!unique||CFGetTypeID(unique)!=CFDataGetTypeID()||CFDataGetLength(unique)!=20||memcmp(CFDataGetBytePtr(unique),cdhash,20)!=0)goto end;
    CFTypeRef ents=CFDictionaryGetValue(info,kSecCodeInfoEntitlementsDict);
    if(ents){
      if(CFGetTypeID(ents)!=CFDictionaryGetTypeID())goto end;
      // Dedicated owner client is not a debugger/JIT/plugin host. Require
      // absence, not a caller-reported hardened runtime flag.
      CFStringRef bad[]={CFSTR("com.apple.security.get-task-allow"),CFSTR("get-task-allow"),CFSTR("com.apple.security.cs.disable-library-validation"),CFSTR("com.apple.security.cs.allow-unsigned-executable-memory"),CFSTR("com.apple.security.cs.allow-dyld-environment-variables"),CFSTR("com.apple.security.cs.disable-executable-page-protection"),CFSTR("com.apple.security.cs.allow-jit"),CFSTR("com.apple.security.cs.debugger")};
      for(unsigned i=0;i<sizeof(bad)/sizeof(bad[0]);i++)if(CFDictionaryContainsKey((CFDictionaryRef)ents,bad[i]))goto end;
    }
    ok=1;
end:
    if(info)CFRelease(info);if(rule)CFRelease(rule);if(code)CFRelease(code);if(requirement)CFRelease(requirement);if(url)CFRelease(url);return ok;
}
*/
import "C"

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate/ownerxpc"
	"golang.org/x/sys/unix"
)

const resilienceOwnerClientFixedPath = "/Library/Application Support/RenCrow/bin/rencrow-owner-module-client"

// The actual installed signing verifier uses the fixed root-owned owner
// client artifact, not a caller path. Recheck all ancestors by descriptor,
// require no ACL permitting unreviewed writes, and validate static signed
// code against the exact pinned requirement/hardened runtime/entitlements.
type resilienceInstalledModuleOwnerEnrollment struct{ policy resilienceModuleOwnerPolicy }

func openModuleRootProtectedFile(path string, executable bool) (*os.File, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, moduleupdate.ErrDenied
	}
	fd, e := unix.Open("/", unix.O_DIRECTORY|unix.O_RDONLY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if e != nil {
		return nil, e
	}
	defer func() {
		if fd >= 0 {
			unix.Close(fd)
		}
	}()
	for n, s := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
		if s == "" || s == "." || s == ".." {
			return nil, moduleupdate.ErrDenied
		}
		var st unix.Stat_t
		if e = unix.Fstat(fd, &st); e != nil || st.Uid != 0 || st.Mode&0o022 != 0 || C.module_no_acl(C.int(fd)) != 1 {
			return nil, moduleupdate.ErrDenied
		}
		flags := unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
		leaf := n == len(strings.Split(strings.TrimPrefix(path, "/"), "/"))-1
		if !leaf {
			flags |= unix.O_DIRECTORY
		}
		next, e := unix.Openat(fd, s, flags, 0)
		if e != nil {
			return nil, e
		}
		unix.Close(fd)
		fd = next
	}
	var st unix.Stat_t
	if e = unix.Fstat(fd, &st); e != nil || st.Uid != 0 || st.Nlink != 1 || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&0o7022 != 0 || (executable && st.Mode&0o111 == 0) || C.module_no_acl(C.int(fd)) != 1 {
		return nil, moduleupdate.ErrDenied
	}
	out := os.NewFile(uintptr(fd), path)
	fd = -1
	return out, nil
}
func verifyModuleOwnerStaticSignature(path string, o *resilienceModuleEnrolledOwner) error {
	if _, e := o.verificationKey(); e != nil {
		return e
	}
	return verifyModuleStaticCode(path, o.Identifier, o.TeamID, o.CDHash)
}
func verifyModuleStaticCode(path, identifier, team, cdhash string) error {
	if !moduleOwnerIdentifier.MatchString(identifier) || !moduleOwnerTeam.MatchString(team) || !moduleOwnerCDHash.MatchString(cdhash) {
		return moduleupdate.ErrDenied
	}
	cd, e := hex.DecodeString(cdhash)
	if e != nil {
		return moduleupdate.ErrDenied
	}
	req := fmt.Sprintf("anchor apple generic and identifier \"%s\" and certificate leaf[subject.OU] = \"%s\" and cdhash H\"%s\"", identifier, team, cdhash)
	pathC, reqC, idC, teamC := C.CString(path), C.CString(req), C.CString(identifier), C.CString(team)
	defer C.free(unsafe.Pointer(pathC))
	defer C.free(unsafe.Pointer(reqC))
	defer C.free(unsafe.Pointer(idC))
	defer C.free(unsafe.Pointer(teamC))
	if C.module_check_static_owner(pathC, reqC, idC, teamC, (*C.uchar)(unsafe.Pointer(&cd[0])), 0) != 1 {
		return moduleupdate.ErrDenied
	}
	return nil
}
func (v resilienceInstalledModuleOwnerEnrollment) VerifyInstalledOwnerEnrollment(ctx context.Context) (ownerxpc.Enrollment, error) {
	zero := ownerxpc.Enrollment{}
	if ctx.Err() != nil || os.Geteuid() != 0 || v.policy.load == nil {
		return zero, moduleupdate.ErrDenied
	}
	p, e := v.policy.load()
	if e != nil || p.Owner == nil {
		return zero, moduleupdate.ErrDenied
	}
	f, e := openModuleRootProtectedFile(resilienceOwnerClientFixedPath, true)
	if e != nil {
		return zero, e
	}
	defer f.Close()
	before, e := f.Stat()
	if e != nil {
		return zero, e
	}
	if e = verifyModuleOwnerStaticSignature(resilienceOwnerClientFixedPath, p.Owner); e != nil {
		return zero, e
	}
	after, e := os.Lstat(resilienceOwnerClientFixedPath)
	if e != nil || !os.SameFile(before, after) {
		return zero, moduleupdate.ErrDenied
	}
	enrollment, e := jsonSHA256(p.Owner)
	if e != nil {
		return zero, e
	}
	// Signing identity enrollment is independent of the changing release
	// policy; each OwnerChallenge binds the latter under the shared lock.
	return ownerxpc.Enrollment{UID: p.Owner.UID, Identifier: p.Owner.Identifier, TeamID: p.Owner.TeamID, CDHash: p.Owner.CDHash, Revision: "owner-" + enrollment}, nil
}

var _ ownerxpc.EnrollmentVerifier = resilienceInstalledModuleOwnerEnrollment{}

func verifyModuleRootPolicyDescriptor(path string, opened *os.File) error {
	f, e := openModuleRootProtectedFile(path, false)
	if e != nil {
		return e
	}
	defer f.Close()
	a, e := f.Stat()
	if e != nil {
		return e
	}
	b, e := opened.Stat()
	if e != nil || !os.SameFile(a, b) {
		return moduleupdate.ErrDenied
	}
	return nil
}

// Separate local fixture-only exact ad-hoc code verification. Production
// owner identity remains Apple anchor/Team signed and must never call this.
func verifyFixtureAdHocStaticCode(path, identifier, cdhash, wantSHA string) error {
	if (identifier != ownerFixtureClientIdentifier && identifier != ownerFixtureBrokerIdentifier) || !moduleOwnerCDHash.MatchString(cdhash) || !resilienceStackStateHashPattern.MatchString(wantSHA) {
		return moduleupdate.ErrDenied
	}
	f, e := openModuleRootProtectedFile(path, true)
	if e != nil {
		return e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil || hex.EncodeToString(h.Sum(nil)) != wantSHA {
		return moduleupdate.ErrDenied
	}
	cd, e := hex.DecodeString(cdhash)
	if e != nil {
		return e
	}
	req := fmt.Sprintf("identifier \"%s\" and cdhash H\"%s\"", identifier, cdhash)
	pc, rc, ic, tc := C.CString(path), C.CString(req), C.CString(identifier), C.CString("")
	defer C.free(unsafe.Pointer(pc))
	defer C.free(unsafe.Pointer(rc))
	defer C.free(unsafe.Pointer(ic))
	defer C.free(unsafe.Pointer(tc))
	if C.module_check_static_owner(pc, rc, ic, tc, (*C.uchar)(unsafe.Pointer(&cd[0])), 1) != 1 {
		return moduleupdate.ErrDenied
	}
	before, e := f.Stat()
	after, ae := os.Lstat(path)
	if e != nil || ae != nil || !os.SameFile(before, after) {
		return moduleupdate.ErrDenied
	}
	return nil
}
