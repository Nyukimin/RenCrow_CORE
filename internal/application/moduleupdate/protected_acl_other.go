//go:build unix && ((darwin && !cgo) || (!darwin && !linux))

package moduleupdate

// No safe descriptor-native ACL proof is available on this build.
func rejectACL(int, bool) error { return ErrDenied }

func rejectObservationACL(fd int, directory, readonly bool) error { return rejectACL(fd, directory) }
