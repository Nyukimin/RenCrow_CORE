//go:build darwin && cgo

package moduleupdate

/*
#include <sys/types.h>
#include <sys/acl.h>
#include <sys/stat.h>
#include <errno.h>

// 1: proven absence; 0: ACL is present or any state is uncertain.
static int no_extended_acl(int fd) {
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
  errno = 0;
  int result = acl_get_entry(acl, ACL_FIRST_ENTRY, &entry);
  int saved = errno;
  acl_free(acl);
  return result == -1 && saved == EINVAL;
}
*/
import "C"

func rejectACL(fd int, _ bool) error {
	if C.no_extended_acl(C.int(fd)) != 1 {
		return ErrDenied
	}
	return nil
}
