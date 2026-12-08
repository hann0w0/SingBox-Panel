//go:build !unix

package agent

func diskUsageRoot() (used, total uint64) {
	return 0, 0
}
