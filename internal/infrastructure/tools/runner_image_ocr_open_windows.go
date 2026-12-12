//go:build windows

package tools

import "os"

func openImageOCRSource(root *os.Root, relativePath string) (*os.File, error) {
	return root.OpenFile(relativePath, os.O_RDONLY, 0)
}
