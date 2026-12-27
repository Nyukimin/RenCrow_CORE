//go:build darwin && cgo

package ownerxpc

import (
	"os"
	"testing"
)

func TestActualNonrootSelfAuditMetadata(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("nonroot only")
	}
	uid, asid, e := (&nativeClientConnection{}).actualSelf()
	if e != nil || uid != uint32(os.Geteuid()) || asid == 0 {
		t.Fatal("self audit metadata unavailable")
	}
}
