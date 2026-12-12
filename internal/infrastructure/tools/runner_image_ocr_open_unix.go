//go:build !windows

package tools

import (
	"os"
	"syscall"
)

func openImageOCRSource(root *os.Root, relativePath string) (*os.File, error) {
	return root.OpenFile(relativePath, os.O_RDONLY|syscall.O_NONBLOCK, 0)
}
