//go:build darwin

package main

import "syscall"

func peakRSSBytes() (uint64, string) {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return 0, "unavailable"
	}
	return uint64(usage.Maxrss), "getrusage ru_maxrss"
}
