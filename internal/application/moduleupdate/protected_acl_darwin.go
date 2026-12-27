//go:build darwin && cgo

package moduleupdate

/*
#include <sys/types.h>
#include <sys/acl.h>
#include <sys/stat.h>
#include <errno.h>

// 1: proven absence or (readonly only) deny-only; 0: otherwise.
static int safe_extended_acl(int fd, int readonly) {
  struct stat first, last;
  if (fstat(fd, &first) != 0) return 0;
  errno = 0;
  acl_t acl = acl_get_fd_np(fd, ACL_TYPE_EXTENDED);
  if (acl == NULL) {
    int saved = errno;
    // Darwin represents a file without an extended ACL as ENOENT. The
    // independent fstat on the same open fd rules out a missing file.
    if (saved != ENOENT || fstat(fd, &last) != 0) return 0;
    return first.st_dev == last.st_dev && first.st_ino == last.st_ino;
  }
  if (acl_valid(acl) != 0) { acl_free(acl); return 0; }
  acl_entry_t entry;
  int index = ACL_FIRST_ENTRY;
  for (int n=0; n<1024; ++n) {
    errno=0;
    int result=acl_get_entry(acl, index, &entry);
    int saved=errno;
    if (result == -1) { acl_free(acl); return saved == EINVAL; }
    if (result != 0 || !readonly) { acl_free(acl); return 0; }
    acl_tag_t tag;
    if (acl_get_tag_type(entry, &tag) != 0 || tag != ACL_EXTENDED_DENY) {
      acl_free(acl); return 0;
    }
    index=ACL_NEXT_ENTRY;
  }
  acl_free(acl);
  return 0; // bounded and fail closed if iterator never finishes

}
*/
import "C"

func rejectACL(fd int, _ bool) error {
	if C.safe_extended_acl(C.int(fd), 0) != 1 {
		return ErrDenied
	}
	return nil
}

func rejectObservationACL(fd int, directory, readonly bool) error {
	if !readonly {
		return rejectACL(fd, directory)
	}
	if C.safe_extended_acl(C.int(fd), 1) != 1 {
		return ErrDenied
	}
	return nil
}
