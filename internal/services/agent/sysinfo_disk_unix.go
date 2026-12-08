//go:build unix

package agent

import "syscall"

func diskUsageRoot() (used, total uint64) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs("/", &stat); err != nil {
		return 0, 0
	}
	bsize := uint64(stat.Bsize)
	total = stat.Blocks * bsize
	free := stat.Bfree * bsize
	if free > total {
		return 0, total
	}
	return total - free, total
}
