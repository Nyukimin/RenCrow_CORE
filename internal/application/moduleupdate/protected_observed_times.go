//go:build darwin || linux

package moduleupdate

import "golang.org/x/sys/unix"

func fileChangeTimes(st unix.Stat_t) ([2]int64, [2]int64, bool) {
	return [2]int64{int64(st.Ctim.Sec), int64(st.Ctim.Nsec)}, [2]int64{int64(st.Mtim.Sec), int64(st.Mtim.Nsec)}, true
}
