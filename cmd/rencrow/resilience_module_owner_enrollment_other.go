//go:build !darwin || !cgo

package main

import (
	"github.com/Nyukimin/RenCrow_CORE/internal/application/moduleupdate"
	"os"
)

// Native ACL and signed owner verification unavailable: no root policy
// admission fallback.
func verifyModuleRootPolicyDescriptor(string, *os.File) error { return moduleupdate.ErrDenied }
