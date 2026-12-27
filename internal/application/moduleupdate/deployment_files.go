//go:build unix

package moduleupdate

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

type nodeID struct{ dev, ino uint64 }

func directoryID(f *os.File, owner int, private bool) (nodeID, error) {
	if f == nil {
		return nodeID{}, ErrDenied
	}
	stat := unix.Stat_t{}
	if err := unix.Fstat(int(f.Fd()), &stat); err != nil {
		return nodeID{}, err
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR || int(stat.Uid) != owner || stat.Mode&0o022 != 0 || private && stat.Mode&0o077 != 0 {
		return nodeID{}, ErrDenied
	}
	return nodeID{uint64(stat.Dev), stat.Ino}, nil
}
func validateFileRefs(owner int, installed, candidate, backup FileRef) error {
	seen := map[struct {
		nodeID
		name string
	}]bool{}
	for i, r := range []FileRef{installed, candidate, backup} {
		if !validEntry(r.Name) || r.OwnerUID < 0 || r.GID < 0 {
			return ErrDenied
		}
		id, err := directoryID(r.Dir, owner, i == 2)
		if err != nil {
			return err
		}
		key := struct {
			nodeID
			name string
		}{id, r.Name}
		if seen[key] {
			return ErrDenied
		}
		seen[key] = true
	}
	if candidate.OwnerUID != owner || installed.OwnerUID != backup.OwnerUID || installed.GID != backup.GID {
		return ErrDenied
	}
	return nil
}

type fileMeta struct {
	uid, gid int
	mode     os.FileMode
	size     int64
	id       nodeID
}

func inspectFile(f *os.File, r FileRef, dirOwner int) (fileMeta, error) {
	st := unix.Stat_t{}
	if err := unix.Fstat(int(f.Fd()), &st); err != nil {
		return fileMeta{}, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || int(st.Uid) != r.OwnerUID || int(st.Gid) != r.GID || st.Mode&0o7022 != 0 || st.Size <= 0 {
		return fileMeta{}, ErrDenied
	}
	// A non-owner-writable input is necessary for a root adapter: a user who
	// owns writable bytes can race a check even in a protected directory.
	if int(st.Uid) != dirOwner && st.Mode&0o200 != 0 {
		return fileMeta{}, ErrDenied
	}
	return fileMeta{int(st.Uid), int(st.Gid), os.FileMode(st.Mode & 0o777), st.Size, nodeID{uint64(st.Dev), st.Ino}}, nil
}
func openFileRef(r FileRef, dirOwner int) (*os.File, fileMeta, error) {
	if !validEntry(r.Name) {
		return nil, fileMeta{}, ErrDenied
	}
	fd, err := unix.Openat(int(r.Dir.Fd()), r.Name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fileMeta{}, err
	}
	f := os.NewFile(uintptr(fd), r.Name)
	meta, err := inspectFile(f, r, dirOwner)
	if err != nil {
		f.Close()
		return nil, fileMeta{}, err
	}
	return f, meta, nil
}

type checkedReader struct {
	ctx context.Context
	r   io.Reader
}

func (r checkedReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
func hashFile(ctx context.Context, f *os.File) (string, int64, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", 0, err
	}
	h := sha256.New()
	n, err := io.Copy(h, checkedReader{ctx, f})
	return hex.EncodeToString(h.Sum(nil)), n, err
}
func checkedInput(ctx context.Context, r FileRef, dirOwner int, want string) (*os.File, fileMeta, error) {
	if !digestPattern.MatchString(want) {
		return nil, fileMeta{}, ErrDenied
	}
	f, meta, err := openFileRef(r, dirOwner)
	if err != nil {
		return nil, fileMeta{}, err
	}
	hash, n, err := hashFile(ctx, f)
	after, statErr := inspectFile(f, r, dirOwner)
	if err != nil || statErr != nil || hash != want || n != meta.size || after != meta {
		f.Close()
		return nil, fileMeta{}, ErrDeploymentUnproven
	}
	return f, meta, nil
}
func (d *DeploymentExecutor) verifyCurrent(ctx context.Context, r FileRef, want string, prior fileMeta) error {
	f, meta, err := checkedInput(ctx, r, d.directoryOwner, want)
	if err != nil {
		return err
	}
	defer f.Close()
	if meta != prior {
		return ErrDeploymentUnproven
	}
	return nil
}
func newStage(dir *os.File) (*os.File, string, error) {
	for i := 0; i < 4; i++ {
		var buf [16]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return nil, "", err
		}
		name := ".rencrow-stage-" + hex.EncodeToString(buf[:])
		fd, err := unix.Openat(int(dir.Fd()), name, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0o600)
		if errors.Is(err, syscall.EEXIST) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return os.NewFile(uintptr(fd), name), name, nil
	}
	return nil, "", ErrDenied
}

// stageCopy preserves approved owner/group/mode, verifies exact staged bytes
// and identity BEFORE publishing, and fsyncs the staged inode. It never edits
// a live or backup inode. Directory ownership excludes external path races.
func (d *DeploymentExecutor) stageCopy(ctx context.Context, dest FileRef, src *os.File, meta fileMeta, want string, verify func(*os.File) error) (string, error) {
	staged, name, err := newStage(dest.Dir)
	if err != nil {
		return "", err
	}
	success := false
	defer func() {
		staged.Close()
		if !success {
			_ = unix.Unlinkat(int(dest.Dir.Fd()), name, 0)
		}
	}()
	if _, err = src.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(staged, h), checkedReader{ctx, src})
	if err != nil || n <= 0 || hex.EncodeToString(h.Sum(nil)) != want {
		return "", ErrDeploymentUnproven
	}
	st := unix.Stat_t{}
	if err = unix.Fstat(int(staged.Fd()), &st); err != nil {
		return "", err
	}
	if int(st.Uid) != meta.uid || int(st.Gid) != meta.gid {
		if err = staged.Chown(meta.uid, meta.gid); err != nil {
			return "", err
		}
	}
	if err = staged.Chmod(meta.mode); err != nil {
		return "", err
	}
	stageRef := dest
	stageRef.Name = name
	stagedMeta, err := inspectFile(staged, stageRef, d.directoryOwner)
	if err != nil || stagedMeta.mode != meta.mode || stagedMeta.uid != meta.uid || stagedMeta.gid != meta.gid || stagedMeta.size != n {
		return "", ErrDeploymentUnproven
	}
	if verify != nil {
		if err = verify(staged); err != nil {
			return "", err
		}
	}
	digest, size, err := hashFile(ctx, staged)
	if err != nil || digest != want || size != n {
		return "", ErrDeploymentUnproven
	}
	if err = staged.Sync(); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	success = true
	return name, nil
}
func (d *DeploymentExecutor) backup(ctx context.Context, installed, backup FileRef, oldDigest string) error {
	source, meta, err := checkedInput(ctx, installed, d.directoryOwner, oldDigest)
	if err != nil {
		return err
	}
	defer source.Close()
	stage, err := d.stageCopy(ctx, backup, source, meta, oldDigest, nil)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(int(backup.Dir.Fd()), stage, 0)
	if err = d.verifyCurrent(ctx, installed, oldDigest, meta); err != nil {
		return err
	}
	// linkat is an atomic NO-REPLACE publication. No overwrite of any old backup.
	if err = unix.Linkat(int(backup.Dir.Fd()), stage, int(backup.Dir.Fd()), backup.Name, 0); err != nil {
		return err
	}
	if err = unix.Unlinkat(int(backup.Dir.Fd()), stage, 0); err != nil {
		return err
	}
	if err = backup.Dir.Sync(); err != nil {
		return err
	}
	check, actual, err := checkedInput(ctx, backup, d.directoryOwner, oldDigest)
	if err != nil {
		return err
	}
	defer check.Close()
	if actual.uid != meta.uid || actual.gid != meta.gid || actual.mode != meta.mode || actual.size != meta.size || actual.id == meta.id {
		return ErrDeploymentUnproven
	}
	return nil
}
func (d *DeploymentExecutor) install(ctx context.Context, installed, candidate FileRef, a ArtifactRecord, oldDigest string) error {
	source, meta, err := checkedInput(ctx, candidate, d.directoryOwner, a.SHA256)
	if err != nil {
		return err
	}
	defer source.Close()
	if meta.size != a.Size {
		return ErrDeploymentUnproven
	}
	return d.replace(ctx, installed, source, oldDigest, a.SHA256, nil, func(f *os.File) error {
		st, err := f.Stat()
		if err != nil || st.Size() != a.Size {
			return ErrDeploymentUnproven
		}
		return d.ArtifactVerifier.Verify(f, a)
	})
}
func (d *DeploymentExecutor) restore(ctx context.Context, installed, backup FileRef, oldDigest, currentDigest string) error {
	source, meta, err := checkedInput(ctx, backup, d.directoryOwner, oldDigest)
	if err != nil {
		return err
	}
	defer source.Close()
	return d.replace(ctx, installed, source, currentDigest, oldDigest, &meta, nil)
}
func (d *DeploymentExecutor) replace(ctx context.Context, installed FileRef, source *os.File, currentDigest, newDigest string, restoreMeta *fileMeta, verify func(*os.File) error) error {
	current, original, err := checkedInput(ctx, installed, d.directoryOwner, currentDigest)
	if err != nil {
		return err
	}
	defer current.Close()
	meta := original
	if restoreMeta != nil {
		meta = *restoreMeta
		if meta.uid != installed.OwnerUID || meta.gid != installed.GID {
			return ErrDenied
		}
	}
	stage, err := d.stageCopy(ctx, installed, source, meta, newDigest, verify)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(int(installed.Dir.Fd()), stage, 0)
	if err = d.verifyCurrent(ctx, installed, currentDigest, original); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	// One atomic name replacement; the previous inode is never written.
	if err = unix.Renameat(int(installed.Dir.Fd()), stage, int(installed.Dir.Fd()), installed.Name); err != nil {
		return err
	}
	if err = installed.Dir.Sync(); err != nil {
		return err
	}
	published, actual, err := checkedInput(ctx, installed, d.directoryOwner, newDigest)
	if err != nil {
		return err
	}
	defer published.Close()
	if actual.uid != meta.uid || actual.gid != meta.gid || actual.mode != meta.mode || actual.id == original.id {
		return fmt.Errorf("%w: installed inode metadata", ErrDeploymentUnproven)
	}
	if verify != nil {
		if err = verify(published); err != nil {
			return err
		}
	}
	return nil
}
