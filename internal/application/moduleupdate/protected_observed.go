//go:build unix

package moduleupdate

import (
	"context"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

type observationStamp struct {
	meta           fileMeta
	mode, nlink    uint64
	change, modify [2]int64
}

// openObservation is a READ ONLY path, not a FileRef usable with any
// replacement operation. User-owned bytes may be read only under the
// explicit ProtectedOnly manifest and exact protected binding.
func (c *ProtectedCatalog) openObservation(spec ProtectedFileSpec, readonly bool) (*os.File, observationStamp, error) {
	if !validSpec(spec) {
		return nil, observationStamp{}, ErrDenied
	}
	owner := spec.OwnerUID
	if spec.PathOwnerUID != nil {
		owner = *spec.PathOwnerUID
	}
	if !readonly && spec.PathOwnerUID != nil && *spec.PathOwnerUID != c.owner {
		return nil, observationStamp{}, ErrDenied
	}
	dir, err := c.openDirObserved(spec.Directory, false, owner, readonly, spec.GroupWritableAncestors)
	if err != nil {
		return nil, observationStamp{}, err
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), spec.Name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, observationStamp{}, err
	}
	f := os.NewFile(uintptr(fd), spec.Name)
	stamp, err := c.inspectObservation(f, spec, readonly)
	if err != nil {
		f.Close()
		return nil, observationStamp{}, err
	}
	return f, stamp, nil
}
func (c *ProtectedCatalog) inspectObservation(f *os.File, spec ProtectedFileSpec, readonly bool) (observationStamp, error) {
	if !readonly {
		if _, err := inspectFile(f, FileRef{OwnerUID: spec.OwnerUID, GID: spec.GID}, c.owner); err != nil {
			return observationStamp{}, err
		}
	}
	st := unix.Stat_t{}
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return observationStamp{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || int(st.Uid) != spec.OwnerUID || int(st.Gid) != spec.GID || st.Mode&0o7022 != 0 || st.Size <= 0 {
		return observationStamp{}, ErrDenied
	}
	if err := rejectObservationACL(int(f.Fd()), false, readonly); err != nil {
		return observationStamp{}, err
	}
	change, modify, ok := fileChangeTimes(st)
	if !ok {
		return observationStamp{}, ErrDenied
	}
	return observationStamp{meta: fileMeta{uid: int(st.Uid), gid: int(st.Gid), mode: os.FileMode(st.Mode & 0o777), size: st.Size, id: nodeID{uint64(st.Dev), st.Ino}}, mode: uint64(st.Mode), nlink: uint64(st.Nlink), change: change, modify: modify}, nil
}

// Verify pinned fd stat/contents and independently reopen the fixed absolute
// path after the read. This catches path swaps, inode/metadata/ctime changes,
// and modified bytes. The result is a point-in-time observation; caller must
// Revalidate after independently establishing the loaded-image/epoch witness.
func (c *ProtectedCatalog) verifyObservation(ctx context.Context, spec ProtectedFileSpec, readonly bool, f *os.File, stamp observationStamp, want string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	before, err := c.inspectObservation(f, spec, readonly)
	if err != nil || before != stamp {
		return "", ErrDeploymentUnproven
	}
	hash, size, err := hashFile(ctx, f)
	after, statErr := c.inspectObservation(f, spec, readonly)
	if err != nil || statErr != nil || after != stamp || size != stamp.meta.size || want != "" && hash != want {
		return "", ErrDeploymentUnproven
	}
	current, pathStamp, err := c.openObservation(spec, readonly)
	if err != nil {
		return "", ErrDeploymentUnproven
	}
	defer current.Close()
	if pathStamp != stamp {
		return "", ErrDeploymentUnproven
	}
	// Re-read through the newly resolved descriptor; compare end state of both.
	pathHash, pathSize, err := hashFile(ctx, current)
	currentAfter, err2 := c.inspectObservation(current, spec, readonly)
	sourceAfter, err3 := c.inspectObservation(f, spec, readonly)
	if err != nil || err2 != nil || err3 != nil || pathHash != hash || pathSize != size || currentAfter != stamp || sourceAfter != stamp {
		return "", ErrDeploymentUnproven
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	return hash, nil
}
