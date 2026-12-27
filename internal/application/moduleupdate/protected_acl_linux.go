//go:build linux

package moduleupdate

import (
	"errors"
	"golang.org/x/sys/unix"
)

func rejectACL(fd int, directory bool) error {
	names := []string{"system.posix_acl_access"}
	if directory {
		names = append(names, "system.posix_acl_default")
	}
	for _, name := range names {
		_, err := unix.Fgetxattr(fd, name, nil)
		if !errors.Is(err, unix.ENODATA) {
			return ErrDenied
		}
	}
	return nil
}

func rejectObservationACL(fd int, directory, readonly bool) error { return rejectACL(fd, directory) }
