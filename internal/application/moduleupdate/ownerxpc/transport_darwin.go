//go:build darwin && cgo

package ownerxpc

/*
#cgo CFLAGS: -fblocks
#include <stdlib.h>
#include "gate_darwin.h"
*/
import "C"
import (
	"crypto/rand"
	"encoding/hex"
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"runtime/cgo"
	"unsafe"
)

type nativePeer struct {
	t  *Transport
	id string
}

// BindInstalledListener binds the sole fixed, already-provisioned inactive
// native listener. Only the separately approved root daemon bootstrap can
// supply it. No public request accepts a pointer or service name.
func (t *Transport) BindInstalledListener(listener unsafe.Pointer) error {
	if t == nil || listener == nil || t.initial.Mode == "adhoc-exact-fixture" {
		return moduleupdate.ErrDenied
	}
	h := cgo.NewHandle(t)
	r := C.CString(t.requirement)
	defer C.free(unsafe.Pointer(r))
	if C.rencrow_xpc_bind_installed_listener((C.xpc_connection_t)(listener), r, C.uintptr_t(h)) != 0 {
		h.Delete()
		return moduleupdate.ErrDenied
	}
	// Listener handle is process-lifetime, never exposed on the wire.
	return nil
}

// BindInstalledFixtureListener is a separate fixed Mach service. A fixture
// broker cannot bind the production channel via this entry point.
func (t *Transport) BindInstalledFixtureListener(listener unsafe.Pointer) error {
	if t == nil || listener == nil {
		return moduleupdate.ErrDenied
	}
	h := cgo.NewHandle(t)
	r := C.CString(t.requirement)
	defer C.free(unsafe.Pointer(r))
	if C.rencrow_xpc_bind_fixture_listener((C.xpc_connection_t)(listener), r, C.uintptr_t(h)) != 0 {
		h.Delete()
		return moduleupdate.ErrDenied
	}
	return nil
}

//export rencrowOwnerXPCAccept
func rencrowOwnerXPCAccept(h C.uintptr_t) C.uintptr_t {
	t := cgo.Handle(h).Value().(*Transport)
	if t.active.Add(1) > 8 {
		t.active.Add(-1)
		return 0
	}
	var id [32]byte
	if _, e := rand.Read(id[:]); e != nil {
		t.active.Add(-1)
		return 0
	}
	return C.uintptr_t(cgo.NewHandle(&nativePeer{t: t, id: hex.EncodeToString(id[:])}))
}

//export rencrowOwnerXPCDelivery
func rencrowOwnerXPCDelivery(h C.uintptr_t, uid, asid C.uint32_t, p unsafe.Pointer, n C.size_t) *C.char {
	if p == nil || n == 0 || n > maxPayload {
		return nil
	}
	s := cgo.Handle(h).Value().(*nativePeer)
	d := &delivery{t: s.t, uid: uint32(uid), asid: uint32(asid), connectionID: s.id}
	d.valid.Store(true)
	defer d.valid.Store(false)
	return C.CString(string(s.t.handle(d, C.GoBytes(p, C.int(n)))))
}

//export rencrowOwnerXPCClose
func rencrowOwnerXPCClose(h C.uintptr_t) {
	x := cgo.Handle(h)
	p := x.Value().(*nativePeer)
	p.t.active.Add(-1)
	x.Delete()
}
