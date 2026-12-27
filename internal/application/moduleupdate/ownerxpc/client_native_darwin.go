//go:build darwin && cgo

package ownerxpc

/*
#cgo LDFLAGS: -lbsm
#include <stdlib.h>
#include "client_darwin.h"
*/
import "C"
import (
	"context"
	"fmt"
	"time"
	"unsafe"
)

type nativeClientConnection struct{ c C.xpc_connection_t }

func OpenInstalledOwnerClient(ctx context.Context, v OwnerClientPinVerifier, s ProtectedOwnerSigner) (*Client, error) {
	if ctx == nil || ctx.Err() != nil || v == nil || s == nil {
		return nil, errClient
	}
	p, e := v.VerifyClientPin(ctx)
	if e != nil || !validPin(p) {
		return nil, errClient
	}
	req := C.CString(fmt.Sprintf("anchor apple generic and identifier \"%s\" and certificate leaf[subject.OU] = \"%s\" and cdhash H\"%s\"", p.BrokerIdentifier, p.BrokerTeamID, p.BrokerCDHash))
	defer C.free(unsafe.Pointer(req))
	native := C.rencrow_owner_client_connect(req)
	if native == nil {
		return nil, errClient
	}
	conn := &nativeClientConnection{c: native}
	uid, _, e := conn.actualSelf()
	if e != nil || uid != p.OwnerUID {
		conn.close()
		return nil, errClient
	}
	client, e := newClient(conn, p, v, s)
	if e != nil {
		conn.close()
	}
	return client, e
}

// OpenInstalledOwnerFixtureClient is separate from the production service.
func OpenInstalledOwnerFixtureClient(ctx context.Context, v OwnerClientPinVerifier, s ProtectedOwnerSigner) (*Client, error) {
	if ctx == nil || ctx.Err() != nil || v == nil || s == nil {
		return nil, errClient
	}
	p, e := v.VerifyClientPin(ctx)
	if e != nil || !validFixturePin(p) {
		return nil, errClient
	}
	requirement := fmt.Sprintf("anchor apple generic and identifier \"%s\" and certificate leaf[subject.OU] = \"%s\" and cdhash H\"%s\"", p.BrokerIdentifier, p.BrokerTeamID, p.BrokerCDHash)
	if p.Mode == "adhoc-exact-fixture" {
		requirement = fmt.Sprintf("identifier \"%s\" and cdhash H\"%s\"", p.BrokerIdentifier, p.BrokerCDHash)
	}
	req := C.CString(requirement)
	defer C.free(unsafe.Pointer(req))
	native := C.rencrow_owner_fixture_client_connect(req)
	if native == nil {
		return nil, errClient
	}
	conn := &nativeClientConnection{c: native}
	uid, _, e := conn.actualSelf()
	if e != nil || uid != p.OwnerUID {
		conn.close()
		return nil, errClient
	}
	client, e := newFixtureClient(conn, p, v, s)
	if e != nil {
		conn.close()
	}
	return client, e
}
func (c *nativeClientConnection) actualSelf() (uint32, uint32, error) {
	var u, a C.uint32_t
	if C.rencrow_owner_client_self(&u, &a) != 0 {
		return 0, 0, errClient
	}
	return uint32(u), uint32(a), nil
}
func (c *nativeClientConnection) exchange(ctx context.Context, b []byte) ([]byte, error) {
	if ctx == nil || ctx.Err() != nil || c.c == nil || len(b) == 0 || len(b) > 8192 {
		return nil, errClient
	}
	bound := 12 * time.Minute
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < bound {
		bound = time.Until(deadline)
	}
	if bound <= 0 {
		return nil, errClient
	}
	var n C.size_t
	p := C.rencrow_owner_client_exchange(c.c, unsafe.Pointer(&b[0]), C.size_t(len(b)), C.int64_t(bound), &n)
	if p == nil {
		return nil, errClient
	}
	defer C.free(unsafe.Pointer(p))
	if n == 0 || n > 8192 || ctx.Err() != nil {
		return nil, errClient
	}
	return C.GoBytes(unsafe.Pointer(p), C.int(n)), nil
}
func (c *nativeClientConnection) close() {
	if c.c != nil {
		C.rencrow_owner_client_close(c.c)
		c.c = nil
	}
}
