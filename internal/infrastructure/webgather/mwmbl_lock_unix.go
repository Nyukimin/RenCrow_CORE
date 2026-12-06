//go:build linux || darwin

package webgather

import (
	"os"

	"golang.org/x/sys/unix"
)

func lockMwmblQuota(file *os.File) error {
	return unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
}
