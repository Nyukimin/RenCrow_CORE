//go:build unix && !darwin && !linux

package moduleupdate

import "golang.org/x/sys/unix"

func fileChangeTimes(unix.Stat_t) ([2]int64, [2]int64, bool) { return [2]int64{}, [2]int64{}, false }
